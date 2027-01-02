package service

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/proc"
)

type managedACPSession struct {
	pendingMu      sync.Mutex
	host           *Handler
	conversationID string

	closedTools map[string]*trackedToolEvent

	thoughtStartMu sync.Mutex
	thoughtStarts  map[string]time.Time

	mirrorMu       sync.Mutex
	mirrors        map[string]*subagentMirror
	openingMirrors map[string]chan struct{}
	dispatches     map[string]subagentDispatchRow

	runtimeID          string
	baseRuntimeID      string
	nodeID             string
	launchRoots        []string // the folders the process was started with
	workspaceRoot      string   // the folders now (session_folders.go); under mu
	workspaceRoots     []string
	accessibleMachines []string
	remoteMounts       []*commonv1.MachinePath
	processCwd         string
	mcpServerID        string
	vtlSessionToken    string

	mp               *proc.ManagedProcess
	launchCommand    []string // the launched program and its arguments: which agent program it runs (L42)
	stdinW           io.WriteCloser
	peer             *acp.Peer
	peerCancel       context.CancelFunc
	setACPSess       func(string)
	unbindMCP        func()
	mountScope       mountScope
	acpSessionID     string
	sessionNewParams acp.SessionNewParams
	agentCaps        *acp.AgentCapabilities
	isV2             bool
	advertisedModes  []string
	configOptionIDs  []string
	// configOptions: the agent's latest full config state for this session (session/new / resume, each
	// session/set_config_option reply, config_option_update); configOptionsSeq counts its updates (L87 model_efforts.go).
	// Both under mu.
	configOptions               []acp.SessionConfigOption
	configOptionsSeq            uint64
	hasLegacyModels             bool
	prefixSHA256                string
	ephemeralCleanupPaths       []string
	trackMode                   acphostv1.AgentTrackMode
	launchAlias                 string
	launchConfigJSON            string
	launchSettings              sessionLaunchSettings
	subagentAliases             []*acphostv1.SubagentModelAlias
	subagentDefault             string
	subagentChoice              string
	modelsBaked                 bool
	restartOnModelChange        bool
	builtinAgent                bool // isBuiltinAgent: every tool it has is Vantaloom's
	hostSubagents               bool // dispatchesHostSubagents, by this launch (the sub-agent model notice)
	acceptsContextGuardian      bool // its adapter declares accepts_context_guardian
	toolProfile                 *harness.ToolAssimilationProfile
	keepsOwnSkillsExcludeSource string
	readableDirsBy              map[string][]string
	launchNativeDirs            []*acphostv1.AcpNativeDirSpec
	dynamicNativeDirs           []acp.NativeDirReport
	lastNativeSyncKey           string
	errorReplyMarker            string
	pendingHandoffPreamble      string
	prompts                     []sentPrompt // what this process was sent, oldest first (prompt_log.go); under mu
	reloadToolsInPlace          bool
	// nativeAutoMode (L75, AcpLaunchPlan.agent_native_auto_mode): "auto" is the agent's own auto mode on this launch;
	// otherwise it is the host's (permission_auto.go).
	nativeAutoMode bool
	// pendingPhases: tool-call phases set before the call's row appeared (a permission request may come first); the row
	// takes its phase when it is created (danger_reflection.go MarkToolCallPhase).
	pendingPhases map[string]string
	// reflectionSlot: one danger reflection at a time per conversation (a forked agent process, or a nested
	// generation, each costs a model request); a second waits for the first within its own round timeout.
	reflectionSlot reflectionSlot

	mu                 sync.Mutex
	closeMu            sync.Mutex
	closed             bool
	superseded         atomic.Bool
	activeTurn         *turnState
	lastTurnMode       string             // the running turn's permission mode, kept when it ends: a background task may still call tools
	taskModeEvalCancel context.CancelFunc // cancels an in-flight L82 post-turn reflection when Stop is clicked
	lastTurnReply      turnReply
	// agentModeID: the mode the agent last said it switched itself to (current_mode_update); "" until it does.
	agentModeID    string
	appliedEffort  string // L92: normalized effort currently active on the underlying agent ("" = default)
	appliedModelID string // L92: model ID last configured on the underlying agent
	// pendingAgentTurn: a turn the agent started while a prompted turn was still settling; it opens once that one has
	// (agent_turn.go).
	pendingAgentTurn        *acp.AgentTurnStartedParams
	resolvedModelID         string
	lastTurnDone            <-chan struct{}
	lastContextUsed         uint64
	lastContextWindow       uint64
	lastContextSegmentsJSON string
	agentCommands           []acp.AvailableCommand
	hasAgentCommands        bool
	compactEventMu          sync.Mutex // Serialize event creation with the final stop patch.
	activeCompactEventID    string
	compactRoundID          string
	commandCut              string
	compacting              bool
	stopCompact             context.CancelFunc
	activeCompactStartedAt  time.Time
	lastCompactEventID      string
	lastCompactAt           time.Time
	suppressUsageCapture    bool
	compactCaptureBuf       *strings.Builder
	handingOverHistory      bool
	approvals               map[string]*pendingApproval
	stderrTail              bytes.Buffer
	// stderrTurnFrom is where the running turn's part of stderrTail starts: a turn's error carries what the agent
	// wrote during it (the process's first turn also what it wrote while starting), not lines from turns long past.
	stderrTurnFrom int
	turnsStarted   int
	takeSeq        uint64
	takes          []inboxTake

	injectedContext     map[string]string
	loadedToolsFP       string
	pendingToolReload   bool
	guardianCompactedAt int64
	guardianReminder    string
	guardianEvalRunning atomic.Bool
}

func (s *managedACPSession) appendStderr(p []byte) (int, error) {
	s.mu.Lock()
	if s.stderrTail.Len()+len(p) > 32*1024 {
		s.stderrTail.Reset()
		s.stderrTurnFrom = 0
	}
	_, _ = s.stderrTail.Write(p)
	s.mu.Unlock()
	return len(p), nil
}

type stderrWriter struct{ s *managedACPSession }

func (w stderrWriter) Write(p []byte) (int, error) { return w.s.appendStderr(p) }

// turnStderrLocked is what the agent wrote to stderr during the running turn (from its start, for the first turn).
// s.mu is held.
func (s *managedACPSession) turnStderrLocked() string {
	b := s.stderrTail.Bytes()
	return strings.TrimSpace(string(b[min(s.stderrTurnFrom, len(b)):]))
}
