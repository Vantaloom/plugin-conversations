// Package service implements `AcpHostService` (`builtin.acp`):
//   - Pure vendor-agnostic ACP v1/v2 JSON-RPC session engine (zero hardcoded per-vendor CLI profiles)
//   - Reactive discovery of standalone per-client `acp.adapter.<id>` plugins (`plugins/acp-*` or `.vtlx` market adapters)
//   - User-editable `RuntimeOverrideConfig` store (`List/Upsert/DeleteRuntimeOverride`) supporting adapter overrides,
//     derived standalone profiles, and custom user-registered ACP clients
//   - Dual-track `MCP-over-ACP` (`mcp/message`) + Loopback Streamable-HTTP MCP bridge delegating 100%
//     of capability discovery, execution, and D-15 policy enforcement to `core.harness` (`HarnessService`)
package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/proto/gen/vantaloom/kernel/v1/kernelv1connect"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/agent_mcp/v1/agent_mcpv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1/agent_processesv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/agent_skills/v1/agent_skillsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1/auto_approvalv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/model_gateway/v1/model_gatewayv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/network_proxy/v1/network_proxyv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/task_mode/v1/task_modev1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/config"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/security"
)

const (
	FallbackStaticHarnessContract = "You are operating inside the Vantaloom Governed Harness. " +
		"Prefer the canonical `vantaloom_*` capability tools (`vantaloom_read_file`, `vantaloom_edit_file`, `vantaloom_write_file`, `vantaloom_glob`, `vantaloom_grep`, `vantaloom_exec`, `vantaloom_process_output`) and any contributed Vantaloom plugin tools. " +
		"Always read an existing file before editing it, and never use shell `cat`/`grep`/`sed` when dedicated file/search/edit tools apply."
)

// Options configures `Handler`.
type Options struct {
	Env                        plugin.RuntimeEnv
	ExtraBinDirs               []string
	KernelClient               kernelv1connect.KernelTransportServiceClient
	HarnessClient              harnessv1connect.HarnessServiceClient
	ConvClient                 conversationsv1connect.ConversationsServiceClient
	ProxyClient                network_proxyv1connect.NetworkProxyServiceClient
	LoomNetClient              loomnetv1connect.LoomNetServiceClient
	RemoteHostClient           func(targetNode string) acp_hostv1connect.AcpHostServiceClient
	SessionFiles               session_filesv1connect.SessionFilesServiceClient
	WorkspaceFiles             WorkspaceFilesAgentRoots
	WorkspaceFilesRaw          workspace_filesv1connect.WorkspaceFilesServiceClient
	RemoteWorkspaceFilesClient func(targetNode string) workspace_filesv1connect.WorkspaceFilesServiceClient
	ProcClient                 agent_processesv1connect.AgentProcessServiceClient
	TermClient                 ptyv1connect.TerminalSessionsServiceClient
	GatewayClient              model_gatewayv1connect.ModelGatewayServiceClient
	DirectAdapters             map[string]acp_hostv1connect.AcpAdapterServiceClient
	TurnContexts               map[string]acp_hostv1connect.AgentTurnContextServiceClient
	AgentMCP                   agent_mcpv1connect.AgentMcpServiceClient
	AgentSkills                agent_skillsv1connect.AgentSkillsServiceClient
	AutoApproval               AutoApproval
	TaskMode                   TaskModeContinuation
}

type inflightLaunch struct {
	cancel context.CancelFunc
}

// Handler implements `AcpHostServiceHandler`.
type Handler struct {
	managed       sync.Map
	batchContext  context.Context
	stopBatches   context.CancelFunc
	batchTails    sync.Map
	directWorkers sync.Map
	sessionTopic  *plugin.TopicPublisher
	acp_hostv1connect.UnimplementedAcpHostServiceHandler

	toolChanges   toolChangeStash
	approvedCalls approvedCalls
	// approvalTrails: how a call was approved, until its row is written (approval_trail.go).
	approvalTrails approvalTrails

	rollbackPlans    sync.Map
	rollbackProgress sync.Map
	historyClient    session_filesv1connect.FileHistoryServiceClient

	convMutationMu    sync.Mutex
	convMutationLocks map[string]*sync.Mutex

	dataDir          string
	timings          *timingLog
	ephemeral        *ephemeralDirs
	masterKey        []byte
	env              plugin.RuntimeEnv
	extraBinDirs     []string
	kernelClient     kernelv1connect.KernelTransportServiceClient
	harnessClient    harnessv1connect.HarnessServiceClient
	convClient       conversationsv1connect.ConversationsServiceClient
	loomNetClient    loomnetv1connect.LoomNetServiceClient
	remoteHostClient acp_hostv1connect.AcpHostServiceClient
	remoteHostFn     func(targetNode string) acp_hostv1connect.AcpHostServiceClient
	gatewayClient    model_gatewayv1connect.ModelGatewayServiceClient
	autoApproval     AutoApproval
	taskMode         TaskModeContinuation
	proxyClient      network_proxyv1connect.NetworkProxyServiceClient

	overridesStore *config.Store[persistedOverridesState]
	modelsStore    *config.Store[persistedDiscoveredModelsState]
	commandsStore  *config.Store[persistedAgentCommandsState]
	toolPrefsStore *config.Store[persistedToolPrefs]
	toolSwitchMu   sync.Mutex
	toolSwitches   map[string]*cachedToolSwitches
	contextFiles   *config.Store[persistedContextSources]
	procSup        *harness.ProcessSupervisor
	grants         *harness.GrantLedger
	audit          *security.AuditLedger
	mcpBridge      *acp.MCPBridge

	importedSessions *config.Store[persistedImportedSessions]
	importLocks      sync.Map

	adapterMu        sync.RWMutex
	watchingTopic    atomic.Bool
	hasInitialSync   atomic.Bool
	directAdapters   map[string]acp_hostv1connect.AcpAdapterServiceClient
	discoveredCaps   map[string]string
	discoveredOwners map[string]string
	adapterClients   sync.Map

	sessMu        sync.Mutex
	sessions      map[string]*managedACPSession
	retired       map[string][]<-chan struct{} // session_handover.go
	launchCancels map[string]*inflightLaunch
	convRoots     map[string][]string
	convRemote    map[string]convRemoteScope
	// launchedSubagents: mcp_tool_scope.go.
	launchedSubagents map[string]launchedSubagents
	closedConvs       map[string]bool
	turnWG            sync.WaitGroup
	approvalMu        sync.RWMutex
	approvalIndex     map[string]*managedACPSession
	approvalSeq       atomic.Uint64
	revSeq            atomic.Uint64
	globalTurnSeq     atomic.Uint64

	inbox             *inboxState
	sessionFiles      session_filesv1connect.SessionFilesServiceClient
	workspaceFiles    WorkspaceFilesAgentRoots
	workspaceFilesRaw workspace_filesv1connect.WorkspaceFilesServiceClient
	remoteWsFilesFn   func(targetNode string) workspace_filesv1connect.WorkspaceFilesServiceClient
	scratchpads       map[string]string
	elicitations      elicitationRegistry
	subagents         subagentRegistry
	watchdog          watchdogState
	procClient        agent_processesv1connect.AgentProcessServiceClient
	termClient        ptyv1connect.TerminalSessionsServiceClient
	pendingTopic      *plugin.TopicPublisher
	nextTurn          nextTurnSettings

	turnContexts []turnContextSource
	agentMCP     agent_mcpv1connect.AgentMcpServiceClient
	agentSkills  agent_skillsv1connect.AgentSkillsServiceClient
	mcpViewsMu   sync.Mutex
	mcpViews     map[string]*mcpToolView
	mcpScopes    map[string]mountScope

	runtimeCacheMu  sync.RWMutex
	cachedRuntimes  []*acphostv1.AgentRuntimeDescriptor
	cachedAt        time.Time
	runtimeCacheGen uint64

	installs runtimeInstalls

	quotaMu    sync.Mutex
	quotaCache map[string]cachedQuotaEntry
}

func NewHandler(dataDir string, opts Options) (*Handler, error) {
	acpDir := filepath.Join(dataDir, "acp-host")
	if err := os.MkdirAll(acpDir, 0o700); err != nil {
		return nil, err
	}
	masterKey, err := loadOrCreateMasterKey(filepath.Join(acpDir, "master.key"))
	if err != nil {
		return nil, err
	}
	auditLedger, err := security.OpenAuditLedger(filepath.Join(acpDir, "audit.ndjson"))
	if err != nil {
		return nil, err
	}
	ovStore, err := config.OpenStore(filepath.Join(acpDir, "runtime-overrides.json"), persistedOverridesState{
		Overrides: map[string]persistedRuntimeOverride{},
	})
	if err != nil {
		_ = auditLedger.Close()
		return nil, err
	}
	modelsStore, err := config.OpenStore(filepath.Join(acpDir, "discovered-models.json"), persistedDiscoveredModelsState{
		ModelsByRuntime: map[string][]persistedModelEntry{},
	})
	if err != nil {
		_ = auditLedger.Close()
		return nil, err
	}
	commandsStore, err := config.OpenStore(filepath.Join(acpDir, "agent-commands.json"), persistedAgentCommandsState{
		CommandsByRuntime: map[string][]acp.AvailableCommand{},
	})
	if err != nil {
		_ = auditLedger.Close()
		return nil, err
	}
	toolPrefsStore, err := config.OpenStore(filepath.Join(acpDir, "session-tool-prefs.json"), persistedToolPrefs{
		DisabledByConversation: map[string][]string{},
	})
	if err != nil {
		_ = auditLedger.Close()
		return nil, err
	}
	contextFiles, err := config.OpenStore(filepath.Join(acpDir, "context-sources.json"), persistedContextSources{
		ByConversation: map[string]contextSourcesSnapshot{},
	})
	if err != nil {
		_ = auditLedger.Close()
		return nil, err
	}
	nextTurn, err := openNextTurnSettings(filepath.Join(acpDir, "next-turn-settings.json"))
	if err != nil {
		_ = auditLedger.Close()
		return nil, err
	}
	importedSessions, err := openImportedSessions(filepath.Join(acpDir, "imported-sessions.json"))
	if err != nil {
		_ = auditLedger.Close()
		return nil, err
	}

	kCli := opts.KernelClient
	if kCli == nil && opts.Env.KernelURL != "" {
		kCli = opts.Env.KernelTransportClient()
	}
	hCli := opts.HarnessClient
	if hCli == nil && opts.Env.KernelURL != "" {
		hCli = harnessv1connect.NewHarnessServiceClient(opts.Env.CapabilityClient("harness"), opts.Env.KernelURL)
	}
	cCli := opts.ConvClient
	if cCli == nil && opts.Env.KernelURL != "" {
		cCli = conversationsv1connect.NewConversationsServiceClient(opts.Env.CapabilityClient("conversations"), opts.Env.KernelURL)
	}
	lnCli := opts.LoomNetClient
	if lnCli == nil && opts.Env.KernelURL != "" {
		lnCli = loomnetv1connect.NewLoomNetServiceClient(opts.Env.CapabilityClient("loomnet"), opts.Env.KernelURL)
	}
	var rhCli acp_hostv1connect.AcpHostServiceClient
	if opts.Env.KernelURL != "" {
		rhCli = acp_hostv1connect.NewAcpHostServiceClient(opts.Env.CapabilityClient("acp-host"), opts.Env.KernelURL)
	}
	var histCli session_filesv1connect.FileHistoryServiceClient
	if opts.Env.KernelURL != "" {
		histCli = session_filesv1connect.NewFileHistoryServiceClient(opts.Env.CapabilityClient("session.file-history"), opts.Env.KernelURL)
	}
	sfCli := opts.SessionFiles
	if sfCli == nil && opts.Env.KernelURL != "" {
		sfCli = session_filesv1connect.NewSessionFilesServiceClient(opts.Env.CapabilityClient("session.files"), opts.Env.KernelURL)
	}
	wfCli := opts.WorkspaceFiles
	if wfCli == nil && opts.Env.KernelURL != "" {
		wfCli = workspace_filesv1connect.NewWorkspaceFilesServiceClient(opts.Env.CapabilityClient("workspaceFiles"), opts.Env.KernelURL)
	}
	wfRawCli := opts.WorkspaceFilesRaw
	if wfRawCli == nil {
		if typed, ok := wfCli.(workspace_filesv1connect.WorkspaceFilesServiceClient); ok {
			wfRawCli = typed
		} else if opts.Env.KernelURL != "" {
			wfRawCli = workspace_filesv1connect.NewWorkspaceFilesServiceClient(opts.Env.CapabilityClient("workspaceFiles"), opts.Env.KernelURL)
		}
	}
	gwCli := opts.GatewayClient
	if gwCli == nil && opts.Env.KernelURL != "" {
		gwCli = model_gatewayv1connect.NewModelGatewayServiceClient(opts.Env.CapabilityClient("model-gateway"), opts.Env.KernelURL)
	}
	procCli := opts.ProcClient
	if procCli == nil && opts.Env.KernelURL != "" {
		procCli = agent_processesv1connect.NewAgentProcessServiceClient(opts.Env.CapabilityClient("terminalSessions"), opts.Env.KernelURL)
	}
	termCli := opts.TermClient
	if termCli == nil && opts.Env.KernelURL != "" {
		termCli = ptyv1connect.NewTerminalSessionsServiceClient(opts.Env.CapabilityClient("terminalSessions"), opts.Env.KernelURL)
	}
	aaCli := opts.AutoApproval
	if aaCli == nil && opts.Env.KernelURL != "" {
		aaCli = auto_approvalv1connect.NewAutoApprovalServiceClient(opts.Env.CapabilityClient("auto-approval"), opts.Env.KernelURL)
	}
	tmCli := opts.TaskMode
	if tmCli == nil && opts.Env.KernelURL != "" {
		tmCli = task_modev1connect.NewTaskModeServiceClient(opts.Env.CapabilityClient("task-mode"), opts.Env.KernelURL)
	}
	pCli := opts.ProxyClient
	if pCli == nil && opts.Env.KernelURL != "" {
		pCli = network_proxyv1connect.NewNetworkProxyServiceClient(opts.Env.CapabilityClient("network.proxy"), opts.Env.KernelURL)
	}

	var turnContexts []turnContextSource
	for _, key := range turnContextKeys {
		cli := opts.TurnContexts[key]
		if cli == nil && opts.Env.KernelURL != "" {
			cli = acp_hostv1connect.NewAgentTurnContextServiceClient(opts.Env.CapabilityClient(turnContextCapability(key)), opts.Env.KernelURL)
		}
		if cli != nil {
			turnContexts = append(turnContexts, turnContextSource{key: key, client: cli})
		}
	}
	mcpCli := opts.AgentMCP
	if mcpCli == nil && opts.Env.KernelURL != "" {
		mcpCli = agent_mcpv1connect.NewAgentMcpServiceClient(opts.Env.CapabilityClient("agent.mcp"), opts.Env.KernelURL)
	}
	skillsCli := opts.AgentSkills
	if skillsCli == nil && opts.Env.KernelURL != "" {
		skillsCli = agent_skillsv1connect.NewAgentSkillsServiceClient(opts.Env.CapabilityClient("agent.skills"), opts.Env.KernelURL)
	}

	directAdapters := make(map[string]acp_hostv1connect.AcpAdapterServiceClient, len(opts.DirectAdapters))
	for k, v := range opts.DirectAdapters {
		rtID := strings.TrimPrefix(strings.TrimSpace(k), AdapterCapabilityPrefix)
		if rtID != "" && v != nil {
			directAdapters[rtID] = v
		}
	}

	h := &Handler{
		dataDir:           dataDir,
		masterKey:         masterKey,
		env:               opts.Env,
		extraBinDirs:      slices.Clone(opts.ExtraBinDirs),
		kernelClient:      kCli,
		harnessClient:     hCli,
		convClient:        cCli,
		loomNetClient:     lnCli,
		remoteHostClient:  rhCli,
		remoteHostFn:      opts.RemoteHostClient,
		gatewayClient:     gwCli,
		autoApproval:      aaCli,
		taskMode:          tmCli,
		proxyClient:       pCli,
		overridesStore:    ovStore,
		modelsStore:       modelsStore,
		commandsStore:     commandsStore,
		toolPrefsStore:    toolPrefsStore,
		nextTurn:          nextTurn,
		toolSwitches:      map[string]*cachedToolSwitches{},
		contextFiles:      contextFiles,
		importedSessions:  importedSessions,
		procSup:           harness.NewProcessSupervisor(),
		grants:            harness.NewGrantLedger(),
		audit:             auditLedger,
		directAdapters:    directAdapters,
		discoveredCaps:    make(map[string]string),
		discoveredOwners:  make(map[string]string),
		sessions:          make(map[string]*managedACPSession),
		launchCancels:     make(map[string]*inflightLaunch),
		inbox:             newInboxState(),
		scratchpads:       make(map[string]string),
		sessionFiles:      sfCli,
		historyClient:     histCli,
		workspaceFiles:    wfCli,
		workspaceFilesRaw: wfRawCli,
		remoteWsFilesFn:   opts.RemoteWorkspaceFilesClient,
		procClient:        procCli,
		termClient:        termCli,
		convRoots:         make(map[string][]string),
		convRemote:        make(map[string]convRemoteScope),
		approvalIndex:     make(map[string]*managedACPSession),
		turnContexts:      turnContexts,
		agentMCP:          mcpCli,
		agentSkills:       skillsCli,
		mcpViews:          make(map[string]*mcpToolView),
		mcpScopes:         make(map[string]mountScope),
	}
	if h.ephemeral, err = openEphemeralDirs(filepath.Join(acpDir, "ephemeral-dirs.json")); err != nil {
		_ = auditLedger.Close()
		return nil, err
	}
	h.timings = newTimingLog(filepath.Join(acpDir, "timing.txt"))
	go h.ephemeral.sweepOrphans()
	go h.sweepOrphanRuntimeDirs()
	h.forgetDeletedAgentsCommands()
	if len(h.pendingInstalls()) > 0 {
		h.ensurePendingInstallPoller()
	}
	h.globalTurnSeq.Store(uint64(time.Now().UnixMilli()))
	h.mcpBridge = acp.NewMCPBridge("vantaloom-harness", "3.0.0", &harnessMCPInvoker{host: h})
	h.mcpBridge.SetVtlHandler(&vtlLoopbackHandler{host: h})
	if opts.Env.KernelURL != "" {
		h.sessionTopic = plugin.NewTopicPublisher(opts.Env, "acp.managed", func() any { return map[string]int64{"revision": time.Now().UnixNano()} })
		h.pendingTopic = plugin.NewTopicPublisher(opts.Env, pendingInputsTopic, h.pendingInputsSnapshot)
		h.pendingTopic.Mark()
	}
	h.batchContext, h.stopBatches = context.WithCancel(context.Background())
	return h, nil
}

func (h *Handler) Close() error {
	defer h.timings.close()
	if h.stopBatches != nil {
		h.stopBatches()
	}
	h.closePendingQuestions()
	if h.sessionTopic != nil {
		defer h.sessionTopic.Close()
	}
	if h.pendingTopic != nil {
		defer h.pendingTopic.Close()
	}
	h.sessMu.Lock()
	all := make([]*managedACPSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		all = append(all, s)
	}
	h.sessions = make(map[string]*managedACPSession)
	launches := make([]*inflightLaunch, 0, len(h.launchCancels))
	for _, inflight := range h.launchCancels {
		launches = append(launches, inflight)
	}
	h.launchCancels = make(map[string]*inflightLaunch)
	h.sessMu.Unlock()

	for _, inflight := range launches {
		inflight.cancel()
	}
	for _, s := range all {
		s.closeNow()
	}
	h.turnWG.Wait()
	h.procSup.CloseAll()
	_ = h.mcpBridge.Close()
	if h.audit != nil {
		return h.audit.Close()
	}
	return nil
}

func (h *Handler) resolveConversationRoots(conversationID, explicitRoot string) (string, []string) {
	if strings.TrimSpace(explicitRoot) != "" {
		clean := filepath.Clean(explicitRoot)
		return clean, []string{clean}
	}
	h.sessMu.Lock()
	roots := slices.Clone(h.convRoots[conversationID])
	h.sessMu.Unlock()
	if len(roots) > 0 {
		return roots[0], roots
	}
	return "", nil
}

func (h *Handler) fetchHarnessContractAndHash(ctx context.Context, conversationID string) (string, string) {
	if h.harnessClient != nil {
		cCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		res, err := h.harnessClient.ListCapabilityTools(cCtx, connect.NewRequest(&harnessv1.ListCapabilityToolsRequest{
			ConversationId: conversationID,
		}))
		cancel()
		if err == nil {
			contract := res.Msg.GetStaticSystemContract()
			if strings.TrimSpace(contract) == "" {
				contract = FallbackStaticHarnessContract
			}
			hash := res.Msg.GetPrefixSha256()
			if len(hash) == 64 {
				return contract, hash
			}
		}
	}
	sum := sha256.Sum256([]byte(FallbackStaticHarnessContract))
	return FallbackStaticHarnessContract, hex.EncodeToString(sum[:])
}
