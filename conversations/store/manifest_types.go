package store

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

type DiskManifest struct {
	Conversation *diskConvHeader    `json:"conversation"`
	Receipts     map[string]string  `json:"receipts,omitempty"`
	Queued       []diskQueuedItem   `json:"queued,omitempty"`
	Artifacts    []diskArtifactItem `json:"artifacts,omitempty"`
}

type diskMachinePath struct {
	NodeID   string `json:"nodeId"`
	Path     string `json:"path"`
	Label    string `json:"label,omitempty"`
	ReadOnly bool   `json:"readOnly,omitempty"`
}

type diskConvHeader struct {
	ID                   string            `json:"id"`
	Title                string            `json:"title"`
	ProjectID            string            `json:"projectId,omitempty"`
	ProjectTitle         string            `json:"projectTitle,omitempty"`
	Preset               string            `json:"preset,omitempty"`
	Runtime              string            `json:"runtime,omitempty"`
	RuntimeName          string            `json:"runtimeName,omitempty"`
	Branch               string            `json:"branch,omitempty"`
	NodeID               string            `json:"nodeId,omitempty"`
	FolderID             string            `json:"folderId,omitempty"`
	Tags                 []string          `json:"tags,omitempty"`
	PullRequests         []uint32          `json:"pullRequests,omitempty"`
	Done                 bool              `json:"done,omitempty"`
	Pinned               bool              `json:"pinned,omitempty"`
	Archived             bool              `json:"archived,omitempty"`
	Unread               bool              `json:"unread,omitempty"`
	Running              bool              `json:"running,omitempty"`
	PendingApproval      bool              `json:"pendingApproval,omitempty"`
	Automation           bool              `json:"automation,omitempty"`
	Peer                 bool              `json:"peer,omitempty"`
	ParentConversationID string            `json:"parentConversationId,omitempty"`
	ParentEventID        string            `json:"parentEventId,omitempty"`
	ParentNodeID         string            `json:"parentNodeId,omitempty"`
	ReadOnly             bool              `json:"readOnly,omitempty"`
	SubagentStatus       string            `json:"subagentStatus,omitempty"`
	WorkspaceRoots       []string          `json:"workspaceRoots,omitempty"`
	AccessibleMachineIDs []string          `json:"accessibleMachineIds,omitempty"`
	RemoteWorkspaces     []diskMachinePath `json:"remoteWorkspaces,omitempty"`
	CreatedBy            string            `json:"createdBy,omitempty"`
	Subscribers          []string          `json:"subscribers,omitempty"`
	CreatedAtUnixMs      int64             `json:"createdAtUnixMs"`
	UpdatedAtUnixMs      int64             `json:"updatedAtUnixMs"`
	RunStartedAtUnixMs   int64             `json:"runStartedAtUnixMs,omitempty"`
	RoundCount           uint32            `json:"roundCount"`
	EventCount           uint64            `json:"eventCount"`
	TotalVolume          uint64            `json:"totalVolume"`
	Revision             uint64            `json:"revision"`
	QueueRevision        uint64            `json:"queueRevision"`
	SortOrder            int64             `json:"sortOrder,omitempty"`
	TrackMode            string            `json:"trackMode,omitempty"`
	ConnectionPoolKey    string            `json:"connectionPoolKey,omitempty"`
	AllowedModelIDs      []string          `json:"allowedModelIds,omitempty"`
	AllowedModelsInit    bool              `json:"allowedModelsInitialized,omitempty"`
	SubagentModelIDs     []string          `json:"subagentModelIds,omitempty"`
	SubagentNoInherit    bool              `json:"subagentInheritDisabled,omitempty"`
	SubagentModelSlots   map[string]string `json:"subagentModelSlots,omitempty"`
	ActiveModelID        string            `json:"activeModelId,omitempty"`
	ActiveEffort         string            `json:"activeEffort,omitempty"`
	ActiveModeID         string            `json:"activeModeId,omitempty"`
	ForkStatus           string            `json:"forkStatus,omitempty"`
	ForkProgressPct      uint32            `json:"forkProgressPct,omitempty"`
	ForkStageLabel       string            `json:"forkStageLabel,omitempty"`
	ForkErrorMessage     string            `json:"forkErrorMessage,omitempty"`
	ForkSpecJSON         string            `json:"forkSpecJson,omitempty"`
	LaunchConfigJSON     string            `json:"launchConfigJson,omitempty"`
	ContextUsedTokens    uint64            `json:"contextUsedTokens,omitempty"`
	ContextWindowTokens  uint64            `json:"contextWindowTokens,omitempty"`
	ContextSegmentsJSON  string            `json:"contextSegmentsJson,omitempty"`
	Temporary            bool              `json:"temporary,omitempty"`
	LastPromptAtMs       int64             `json:"lastUserPromptAtUnixMs,omitempty"`
	TemporarySinceMs     int64             `json:"temporarySinceUnixMs,omitempty"`
	CleanupError         string            `json:"temporaryCleanupError,omitempty"`
}

type diskQueuedItem struct {
	ID              string           `json:"id"`
	Content         string           `json:"content"`
	Attachments     []DiskAttachment `json:"attachments,omitempty"`
	CreatedAtUnixMs int64            `json:"createdAtUnixMs"`
	Kind            string           `json:"kind,omitempty"`
	Trigger         *diskSendTrigger `json:"trigger,omitempty"`
	Source          string           `json:"source,omitempty"`
	SourceLabel     string           `json:"sourceLabel,omitempty"`
}

type diskSendTrigger struct {
	Kind          string `json:"kind,omitempty"`
	DelayMs       int64  `json:"delayMs,omitempty"`
	Anchor        string `json:"anchor,omitempty"`
	Pattern       string `json:"pattern,omitempty"`
	ArmedAtUnixMs int64  `json:"armedAtUnixMs,omitempty"`
}

func triggerToDisk(t *conversationsv1.SendTrigger) *diskSendTrigger {
	if t == nil {
		return nil
	}
	return &diskSendTrigger{Kind: t.GetKind(), DelayMs: t.GetDelayMs(), Anchor: t.GetAnchor(), Pattern: t.GetPattern(), ArmedAtUnixMs: t.GetArmedAtUnixMs()}
}

func triggerFromDisk(t *diskSendTrigger) *conversationsv1.SendTrigger {
	if t == nil {
		return nil
	}
	return &conversationsv1.SendTrigger{Kind: t.Kind, DelayMs: t.DelayMs, Anchor: t.Anchor, Pattern: t.Pattern, ArmedAtUnixMs: t.ArmedAtUnixMs}
}

type diskArtifactItem struct {
	ID              string       `json:"id"`
	ConversationID  string       `json:"conversationId"`
	Name            string       `json:"name"`
	Kind            string       `json:"kind"`
	MimeType        string       `json:"mimeType,omitempty"`
	Summary         string       `json:"summary,omitempty"`
	Blob            *DiskBlobRef `json:"blob,omitempty"`
	Width           uint32       `json:"width,omitempty"`
	Height          uint32       `json:"height,omitempty"`
	ImgFormat       string       `json:"imgFormat,omitempty"`
	CreatedAtUnixMs int64        `json:"createdAtUnixMs"`
	UpdatedAtUnixMs int64        `json:"updatedAtUnixMs"`
	RoundID         string       `json:"roundId,omitempty"`
	Version         uint32       `json:"version,omitempty"`
	SourcePath      string       `json:"sourcePath,omitempty"`
	SourceNodeID    string       `json:"sourceNodeId,omitempty"`
}

type diskGlobalOrg struct {
	Folders []diskFolderItem `json:"folders"`
	Tags    *[]string        `json:"tags,omitempty"`
}

type diskFolderItem struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	SortOrder       uint32 `json:"sortOrder"`
	CreatedAtUnixMs int64  `json:"createdAtUnixMs"`
	ParentFolderID  string `json:"parentFolderId,omitempty"`
}

func machinePathsToDisk(in []*commonv1.MachinePath) []diskMachinePath {
	if len(in) == 0 {
		return nil
	}
	out := make([]diskMachinePath, 0, len(in))
	for _, m := range in {
		if m == nil || strings.TrimSpace(m.GetPath()) == "" {
			continue
		}
		out = append(out, diskMachinePath{
			NodeID:   strings.TrimSpace(m.GetNodeId()),
			Path:     strings.TrimSpace(m.GetPath()),
			Label:    strings.TrimSpace(m.GetLabel()),
			ReadOnly: m.GetReadOnly(),
		})
	}
	return out
}

func machinePathsFromDisk(in []diskMachinePath) []*commonv1.MachinePath {
	if len(in) == 0 {
		return nil
	}
	out := make([]*commonv1.MachinePath, 0, len(in))
	for _, m := range in {
		if strings.TrimSpace(m.Path) == "" {
			continue
		}
		out = append(out, &commonv1.MachinePath{
			NodeId:   strings.TrimSpace(m.NodeID),
			Path:     strings.TrimSpace(m.Path),
			Label:    strings.TrimSpace(m.Label),
			ReadOnly: m.ReadOnly,
		})
	}
	return out
}

// canonicalizeConversationWorkspaces partitions raw workspace roots and explicit remote mounts via node.PartitionWorkspaces,
// extracting any "machine://<nodeId>/<path>" entries into remote_workspaces without escalating ReadOnly:true or folder-scoped
// RemoteWorkspaces mounts into whole-machine `accessible_machine_ids`.
func canonicalizeConversationWorkspaces(
	rawRoots []string,
	explicitRemote []*commonv1.MachinePath,
	rawAccessible []string,
	selfNodeID string,
	routes map[string]string,
) (localRoots []string, remoteMounts []*commonv1.MachinePath, accessibleMachines []string) {
	localRoots, remoteMounts, _ = node.PartitionWorkspaces(rawRoots, explicitRemote, selfNodeID)
	resolve := func(id string) string {
		if target := routes[id]; target != "" {
			return target
		}
		return id
	}
	// Merge equivalent mounts before deriving legacy URI grants. The URI
	// and its explicit read-only restriction may use different aliases.
	if len(routes) > 0 {
		for _, mount := range remoteMounts {
			target := resolve(mount.NodeId)
			if target != selfNodeID || filepath.IsAbs(mount.Path) {
				mount.NodeId = target
			}
		}
		localRoots, remoteMounts, _ = node.PartitionWorkspaces(localRoots, remoteMounts, selfNodeID)
	}
	seen := make(map[string]bool, len(rawAccessible)+len(rawRoots))
	addMachine := func(raw string) {
		n := resolve(node.NormalizeID(raw))
		if node.IsLocal(n, selfNodeID) || seen[n] {
			return
		}
		seen[n] = true
		accessibleMachines = append(accessibleMachines, n)
	}
	for _, id := range rawAccessible {
		addMachine(id)
	}
	for _, raw := range rawRoots {
		nID, p, isRem := node.ParseWorkspaceURI(raw, selfNodeID)
		nID = resolve(nID)
		if !isRem || node.IsLocal(nID, selfNodeID) {
			continue
		}
		// Only legacy writable `machine://` entries in WorkspaceRoots imply machine access; if an explicit RemoteWorkspaces
		// entry marks that mount `ReadOnly: true`, never escalate the machine into AccessibleMachineIds.
		isRO := false
		for _, rm := range remoteMounts {
			if rm != nil && rm.GetNodeId() == nID && rm.GetPath() == p && rm.GetReadOnly() {
				isRO = true
				break
			}
		}
		if !isRO {
			addMachine(nID)
		}
	}
	return localRoots, remoteMounts, accessibleMachines
}

func cloneConvItem(c *conversationsv1.ConversationItem) *conversationsv1.ConversationItem {
	if c == nil {
		return nil
	}
	return proto.Clone(c).(*conversationsv1.ConversationItem)
}

func cloneQueuedSlice(src []*conversationsv1.QueuedPromptItem) []*conversationsv1.QueuedPromptItem {
	if len(src) == 0 {
		return nil
	}
	out := make([]*conversationsv1.QueuedPromptItem, len(src))
	for i, q := range src {
		out[i] = proto.Clone(q).(*conversationsv1.QueuedPromptItem)
	}
	return out
}

func cloneFolderSlice(src []*conversationsv1.ConversationFolderItem) []*conversationsv1.ConversationFolderItem {
	if len(src) == 0 {
		return nil
	}
	out := make([]*conversationsv1.ConversationFolderItem, len(src))
	for i, f := range src {
		out[i] = proto.Clone(f).(*conversationsv1.ConversationFolderItem)
	}
	return out
}

// SanitizeDirKey maps any logical conversation ID into a pure ASCII filesystem-safe directory token.
func SanitizeDirKey(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "empty"
	}
	var b strings.Builder
	b.Grow(len(id) + 8)
	for i := range len(id) {
		ch := id[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' {
			b.WriteByte(ch)
		} else {
			fmt.Fprintf(&b, "_x%02x", ch)
		}
	}
	res := b.String()
	if len(res) > 120 {
		h := fnv.New64a()
		_, _ = h.Write([]byte(id))
		res = fmt.Sprintf("%s_%016x", res[:80], h.Sum64())
	}
	return res
}

func BucketHex(id string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return fmt.Sprintf("%02x", h.Sum32()&0xff)
}

func GenerateID(prefix string) string {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	return fmt.Sprintf("%s-%x-%s", prefix, time.Now().UnixMilli(), hex.EncodeToString(rnd[:]))
}

var _ = slices.Clone[[]string]
