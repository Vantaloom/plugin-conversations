package store

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/arena"
	"vantaloom.dev/sdk/go/node"
)

// convEntry holds the always-in-memory lightweight header of a conversation (zero open FDs when cold).
type convEntry struct {
	receipts map[string]string
	mu       sync.RWMutex
	dir      string
	header   *conversationsv1.ConversationItem
	queued   []*conversationsv1.QueuedPromptItem
	arts     []*conversationsv1.ConversationArtifactItem
	deleted  bool
	// pendingBy: which sources (acp-host, harness…) are waiting on the user here; header.PendingApproval is "any" (R9).
	// In memory only: a restart ends every turn and approval, and the next update from any source settles the flag.
	pendingBy map[string]bool

	writeMu       sync.Mutex
	idx           *ConvIndex
	eventFile     *os.File
	packWriter    *PackWriter
	liveEvents    map[string]*DiskEventRecord
	liveBaseline  map[string]DiskEventRecord
	dirtyIndex    bool
	dirtyManifest bool
	lruElem       *list.Element
}

type Options struct {
	RootDir          string
	NodeID           string
	FDPoolCapacity   int
	ActiveCacheLimit int
	// SessionFolders owns each conversation's file folder (builtin.session-files): it is forked and deleted
	// together with the conversation. nil = no folders (tests).
	SessionFolders SessionFolders
	// HubRoutes maps known registration IDs to this host's routable node IDs.
	HubRoutes func() map[string]string
}

// SessionFolders is the conversation file folder owner, reached over RPC (see main.go).
type SessionFolders interface {
	// Fork gives targetID a copy of sourceID's folder and names both downloads folders (fork_attachments.go).
	Fork(ctx context.Context, sourceID, targetID string) (ForkedDownloads, error)
	// Delete removes the conversation's folder; keepInUse = what a process still holds stays and is returned (L62).
	Delete(ctx context.Context, conversationID string, keepInUse bool) (kept []string, err error)
}

// Engine manages all conversations on disk with 2-hex sharding, bounded FD LRU pool,
// per-conversation Single-Writer serialization, and O(1) 64B VTLRI004 rounds.idx lookups.
type Engine struct {
	sessionFolders SessionFolders
	hubRoutes      func() map[string]string
	nodeID         string
	rootDir        string
	convsDir       string
	orgPath        string

	fdPool *FDPool
	ioSem  chan struct{}
	zstd   *arena.ZstdCodec

	dirMu   sync.RWMutex
	entries map[string]*convEntry
	folders []*conversationsv1.ConversationFolderItem
	tags    []string

	cacheMu    sync.Mutex
	cacheLimit int
	activeLRU  *list.List // *convEntry

	idemMu   sync.Mutex
	idemRing []string
	idemMap  map[string]any
	idemPos  int

	subMu     sync.RWMutex
	nextSubID uint64
	subs      map[uint64]*Subscriber
	streamSeq atomic.Uint64
	stopFlush chan struct{}
	flushDone chan struct{}
	closed    atomic.Bool
}

func OpenEngine(opts Options) (*Engine, error) {
	RaiseFDLimit()
	if opts.RootDir == "" {
		return nil, errors.New("store: RootDir is required")
	}
	softLimit := CurrentFDSoftLimit()
	fdCap := opts.FDPoolCapacity
	if fdCap <= 0 {
		fdCap = DefaultFDPoolCapacity
	}
	activeCap := opts.ActiveCacheLimit
	if activeCap <= 0 {
		activeCap = 48
	}
	ioConcurrency := 128
	if softLimit > 0 && softLimit < 2048 {
		fdCap = min(fdCap, max(16, softLimit/4))
		activeCap = min(activeCap, max(8, softLimit/24))
		ioConcurrency = max(12, softLimit/8)
	}

	convsDir := filepath.Join(opts.RootDir, "conversations")
	if err := os.MkdirAll(convsDir, 0o755); err != nil {
		return nil, err
	}
	codec, err := arena.NewZstdCodec(nil)
	if err != nil {
		return nil, err
	}

	eng := &Engine{
		sessionFolders: opts.SessionFolders,
		hubRoutes:      opts.HubRoutes,
		nodeID:         node.NormalizeID(opts.NodeID),
		rootDir:        opts.RootDir,
		convsDir:       convsDir,
		orgPath:        filepath.Join(opts.RootDir, "organization.json"),
		fdPool:         NewFDPool(fdCap),
		ioSem:          make(chan struct{}, ioConcurrency),
		zstd:           codec,
		entries:        make(map[string]*convEntry, 128),
		tags:           slices.Clone(DefaultTags),
		cacheLimit:     activeCap,
		activeLRU:      list.New(),
		idemRing:       make([]string, 512),
		idemMap:        make(map[string]any, 512),
		subs:           make(map[uint64]*Subscriber),
		stopFlush:      make(chan struct{}),
		flushDone:      make(chan struct{}),
	}

	eng.loadOrganization()
	if err := eng.scanAllManifests(); err != nil {
		codec.Close()
		eng.fdPool.Close()
		return nil, err
	}
	go eng.checkpointLoop()
	return eng, nil
}

func (e *Engine) FDPool() *FDPool { return e.fdPool }
func (e *Engine) NodeID() string  { return e.nodeID }

func (e *Engine) ConvDir(id string) string {
	return filepath.Join(e.convsDir, BucketHex(id), SanitizeDirKey(id))
}

func (e *Engine) loadOrganization() {
	raw, err := os.ReadFile(e.orgPath)
	if err != nil {
		return
	}
	var org diskGlobalOrg
	if json.Unmarshal(raw, &org) != nil {
		return
	}
	folders := make([]*conversationsv1.ConversationFolderItem, 0, len(org.Folders))
	for _, f := range org.Folders {
		if f.ID == "" {
			continue
		}
		folders = append(folders, &conversationsv1.ConversationFolderItem{
			Id:              f.ID,
			Name:            f.Name,
			SortOrder:       f.SortOrder,
			CreatedAtUnixMs: f.CreatedAtUnixMs,
			ParentFolderId:  f.ParentFolderID,
		})
	}
	e.folders = folders
	if org.Tags != nil {
		e.tags = slices.Clone(*org.Tags)
	}
}

func (e *Engine) saveOrganizationLocked() error {
	tagsCopy := slices.Clone(e.tags)
	if tagsCopy == nil {
		tagsCopy = []string{}
	}
	org := diskGlobalOrg{
		Folders: make([]diskFolderItem, 0, len(e.folders)),
		Tags:    &tagsCopy,
	}
	for _, f := range e.folders {
		org.Folders = append(org.Folders, diskFolderItem{
			ID:              f.GetId(),
			Name:            f.GetName(),
			SortOrder:       f.GetSortOrder(),
			CreatedAtUnixMs: f.GetCreatedAtUnixMs(),
			ParentFolderID:  f.GetParentFolderId(),
		})
	}
	raw, err := json.MarshalIndent(org, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(e.orgPath, append(raw, '\n'), true)
}

func (e *Engine) mergeCustomTags(tags []string) {
	e.dirMu.Lock()
	changed := false
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t != "" && !slices.Contains(e.tags, t) {
			e.tags = append(e.tags, t)
			changed = true
		}
	}
	if changed {
		_ = e.saveOrganizationLocked()
	}
	e.dirMu.Unlock()
}

type Subscriber struct {
	id       uint64
	activeID string
	// directoryOnly: no event-level deltas at all (backend plugins watching conversation state).
	directoryOnly bool
	ch            chan *conversationsv1.WatchConversationsResponse
}

func (s *Subscriber) Chan() <-chan *conversationsv1.WatchConversationsResponse {
	return s.ch
}

func (e *Engine) nextDeltaHeader(op commonv1.DeltaOp, entityID string, entityRev uint64) *commonv1.EntityDeltaHeader {
	return &commonv1.EntityDeltaHeader{
		StreamSeq:        e.streamSeq.Add(1),
		Op:               op,
		EntityId:         entityID,
		EntityRevision:   entityRev,
		OccurredAtUnixMs: time.Now().UnixMilli(),
		NodeId:           e.nodeID,
	}
}

func (e *Engine) Subscribe(activeConversationID string, directoryOnly bool) *Subscriber {
	sub := &Subscriber{
		activeID:      strings.TrimSpace(activeConversationID),
		directoryOnly: directoryOnly,
		ch:            make(chan *conversationsv1.WatchConversationsResponse, 256),
	}
	e.subMu.Lock()
	e.nextSubID++
	sub.id = e.nextSubID
	e.subs[sub.id] = sub
	e.subMu.Unlock()
	return sub
}

func (e *Engine) Unsubscribe(sub *Subscriber) {
	if sub == nil {
		return
	}
	e.subMu.Lock()
	if _, ok := e.subs[sub.id]; ok {
		delete(e.subs, sub.id)
		close(sub.ch)
	}
	e.subMu.Unlock()
}

func (e *Engine) broadcast(msg *conversationsv1.WatchConversationsResponse) {
	if msg != nil && msg.NodeId == "" {
		msg.NodeId = e.nodeID
	}
	e.subMu.RLock()
	defer e.subMu.RUnlock()
	if len(e.subs) == 0 {
		return
	}
	isEventDelta := msg.GetKind() == conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_EVENT_APPEND ||
		msg.GetKind() == conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_EVENT_PATCH ||
		msg.GetKind() == conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_EVENT_REMOVE

	for _, s := range e.subs {
		if isEventDelta && (s.directoryOnly || (s.activeID != "" && s.activeID != msg.GetConversationId())) {
			continue
		}
		cloned := proto.Clone(msg).(*conversationsv1.WatchConversationsResponse)
		select {
		case s.ch <- cloned:
		default:
		}
	}
}

func (e *Engine) broadcastConvUpsert(op commonv1.DeltaOp, conv *conversationsv1.ConversationItem) {
	if conv == nil {
		return
	}
	e.broadcast(&conversationsv1.WatchConversationsResponse{
		Header:         e.nextDeltaHeader(op, conv.GetId(), conv.GetRevision()),
		Kind:           conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_UPSERT,
		ConversationId: conv.GetId(),
		Conversation:   cloneConvItem(conv),
	})
}

func (e *Engine) broadcastConvRemove(convID string, rev uint64) {
	e.broadcast(&conversationsv1.WatchConversationsResponse{
		Header:         e.nextDeltaHeader(commonv1.DeltaOp_DELTA_OP_REMOVE, convID, rev),
		Kind:           conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_REMOVE,
		ConversationId: convID,
	})
}

func (e *Engine) broadcastEventAppend(convID string, conv *conversationsv1.ConversationItem, ev *conversationsv1.ConversationEventItem) {
	if ev == nil {
		return
	}
	e.broadcast(&conversationsv1.WatchConversationsResponse{
		Header:         e.nextDeltaHeader(commonv1.DeltaOp_DELTA_OP_UPSERT, ev.GetId(), max(1, ev.GetRev())),
		Kind:           conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_EVENT_APPEND,
		ConversationId: convID,
		Conversation:   cloneConvItem(conv),
		Event:          CloneProtoEvent(ev),
	})
}

func (e *Engine) broadcastEventPatch(convID string, ev *conversationsv1.ConversationEventItem) {
	if ev == nil {
		return
	}
	e.broadcast(&conversationsv1.WatchConversationsResponse{
		Header:         e.nextDeltaHeader(commonv1.DeltaOp_DELTA_OP_PATCH, ev.GetId(), max(1, ev.GetRev())),
		Kind:           conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_EVENT_PATCH,
		ConversationId: convID,
		Event:          CloneProtoEvent(ev),
	})
}

func (e *Engine) broadcastEventRemove(convID, evID string) {
	e.broadcast(&conversationsv1.WatchConversationsResponse{
		Header:         e.nextDeltaHeader(commonv1.DeltaOp_DELTA_OP_REMOVE, evID, 1),
		Kind:           conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_EVENT_REMOVE,
		ConversationId: convID,
	})
}

func (e *Engine) broadcastFoldersUpdated(op commonv1.DeltaOp, entityID string, folders []*conversationsv1.ConversationFolderItem, tags []string) {
	e.broadcast(&conversationsv1.WatchConversationsResponse{
		Header:  e.nextDeltaHeader(op, entityID, 1),
		Kind:    conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_FOLDERS_UPDATED,
		Folders: cloneFolderSlice(folders),
		Tags:    slices.Clone(tags),
	})
}

func (e *Engine) broadcastQueueUpdated(convID string, queueRev uint64, queued []*conversationsv1.QueuedPromptItem) {
	e.broadcast(&conversationsv1.WatchConversationsResponse{
		Header:         e.nextDeltaHeader(commonv1.DeltaOp_DELTA_OP_UPSERT, convID, queueRev),
		Kind:           conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_QUEUE_UPDATED,
		ConversationId: convID,
		QueueRevision:  queueRev,
		Queued:         cloneQueuedSlice(queued),
	})
}

func (e *Engine) broadcastArtifactUpsert(convID string, item *conversationsv1.ConversationArtifactItem, rev uint64) {
	if item == nil {
		return
	}
	e.broadcast(&conversationsv1.WatchConversationsResponse{
		Header:         e.nextDeltaHeader(commonv1.DeltaOp_DELTA_OP_UPSERT, item.GetId(), rev),
		Kind:           conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_ARTIFACT_UPSERT,
		ConversationId: convID,
		Artifact:       proto.Clone(item).(*conversationsv1.ConversationArtifactItem),
	})
}

func (e *Engine) broadcastArtifactRemove(convID, artID string, rev uint64) {
	e.broadcast(&conversationsv1.WatchConversationsResponse{
		Header:         e.nextDeltaHeader(commonv1.DeltaOp_DELTA_OP_REMOVE, artID, rev),
		Kind:           conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_ARTIFACT_REMOVE,
		ConversationId: convID,
	})
}
