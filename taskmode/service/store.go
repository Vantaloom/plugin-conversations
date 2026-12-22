package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	tmv1 "vantaloom.dev/proto/gen/vantaloom/plugins/task_mode/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/task_mode/v1/task_modev1connect"
	storagev1 "vantaloom.dev/proto/gen/vantaloom/storage/v1"
	"vantaloom.dev/proto/gen/vantaloom/storage/v1/storagev1connect"
	"vantaloom.dev/sdk/go/diskusage"
	"vantaloom.dev/sdk/go/fsutil"
	"vantaloom.dev/sdk/go/node"
)

// Conversations is the subset of ConversationsService builtin.task-mode uses.
type Conversations interface {
	ListConversations(context.Context, *connect.Request[conversationsv1.ListConversationsRequest]) (*connect.Response[conversationsv1.ListConversationsResponse], error)
	WatchConversations(context.Context, *connect.Request[conversationsv1.WatchConversationsRequest]) (*connect.ServerStreamForClient[conversationsv1.WatchConversationsResponse], error)
	AppendConversationEvent(context.Context, *connect.Request[conversationsv1.AppendConversationEventRequest]) (*connect.Response[conversationsv1.AppendConversationEventResponse], error)
	PatchConversationEvent(context.Context, *connect.Request[conversationsv1.PatchConversationEventRequest]) (*connect.Response[conversationsv1.PatchConversationEventResponse], error)
}

// ReflectionAgents is the reflection endpoint on acp-host (L75 / L82 Phase 2).
type ReflectionAgents interface {
	AskPendingCallReflection(context.Context, *connect.Request[acphostv1.AskPendingCallReflectionRequest]) (*connect.Response[acphostv1.AskPendingCallReflectionResponse], error)
}

type TopicPublishFunc func(ctx context.Context, topic string, payload any) error

type Options struct {
	DataDir       string
	NodeID        string
	Conversations Conversations
	Agents        ReflectionAgents
	PublishTopic  TopicPublishFunc
	Now           func() time.Time
}

type Service struct {
	task_modev1connect.UnimplementedTaskModeServiceHandler

	root    string
	nodeID  string
	convs   Conversations
	agents  ReflectionAgents
	publish TopicPublishFunc
	now     func() time.Time

	mu         sync.Mutex
	records    map[string]*taskRecord
	knownConvs map[string]bool
	dirLoaded  bool
}

var safeIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func New(opts Options) (*Service, error) {
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("task-mode requires DataDir")
	}
	root := filepath.Join(opts.DataDir, "task-mode")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	nID := strings.TrimSpace(opts.NodeID)
	if nID == "" {
		nID = node.LocalID
	}
	s := &Service{
		root:       root,
		nodeID:     nID,
		convs:      opts.Conversations,
		agents:     opts.Agents,
		publish:    opts.PublishTopic,
		now:        nowFn,
		records:    map[string]*taskRecord{},
		knownConvs: map[string]bool{},
	}
	if err := s.loadAllFromDisk(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) effectiveNodeID() string {
	if id := strings.TrimSpace(s.nodeID); id != "" {
		return id
	}
	return node.LocalID
}

func (s *Service) stateProto(r *taskRecord) *tmv1.TaskModeState {
	p := r.toProto()
	p.NodeId = s.effectiveNodeID()
	return p
}

func (s *Service) recordPath(convID string) (string, error) {
	convID = strings.TrimSpace(convID)
	if convID == "" || !safeIDRe.MatchString(convID) {
		return "", fmt.Errorf("invalid conversation_id %q", convID)
	}
	return filepath.Join(s.root, convID+".json"), nil
}

func (s *Service) loadAllFromDisk() error {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(s.root, e.Name()))
		if rErr != nil {
			continue
		}
		var rec taskRecord
		if json.Unmarshal(raw, &rec) == nil && strings.TrimSpace(rec.ConversationID) != "" {
			s.records[rec.ConversationID] = &rec
		}
	}
	return nil
}

func (s *Service) getRecordLocked(convID string) *taskRecord {
	if rec := s.records[convID]; rec != nil {
		return rec
	}
	return nil
}

func (s *Service) getOrCreateLocked(convID string) *taskRecord {
	rec := s.records[convID]
	if rec == nil {
		rec = newTaskRecord(convID)
		s.records[convID] = rec
	}
	return rec
}

func (s *Service) saveRecordLocked(rec *taskRecord) error {
	path, err := s.recordPath(rec.ConversationID)
	if err != nil {
		return err
	}
	rec.UpdatedAtUnixMs = s.now().UnixMilli()
	rec.Revision++
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(path, raw, false)
}

func (s *Service) deleteConversationRecord(convID string) {
	s.mu.Lock()
	existed := s.records[convID] != nil
	delete(s.records, convID)
	delete(s.knownConvs, convID)
	path, err := s.recordPath(convID)
	s.mu.Unlock()
	if err == nil {
		_ = os.Remove(path)
	}
	if existed {
		s.notifyUpdated(convID)
	}
}

func (s *Service) notifyUpdated(convID string) {
	if s.publish == nil || strings.TrimSpace(convID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.publish(ctx, UpdatedTopic, map[string]any{"conversationId": convID, "nodeId": s.effectiveNodeID()})
}

// Reconcile syncs known conversations (including archived ones) from the conversation store and removes task-mode
// records whose conversation was deleted while the plugin was offline (L82 §12).
func (s *Service) Reconcile(ctx context.Context) error {
	if s.convs == nil {
		return nil
	}
	live := map[string]bool{}
	cursor := ""
	for {
		res, err := s.convs.ListConversations(ctx, connect.NewRequest(&conversationsv1.ListConversationsRequest{
			Target:          &commonv1.NodeTarget{NodeId: "local"},
			IncludeArchived: true,
			Page:            &commonv1.PageRequest{Limit: 2000, Cursor: cursor},
		}))
		if err != nil {
			return err
		}
		for _, it := range res.Msg.GetItems() {
			if id := strings.TrimSpace(it.GetId()); id != "" {
				live[id] = true
			}
		}
		cursor = res.Msg.GetPageMeta().GetNextCursor()
		if cursor == "" {
			break
		}
	}
	var stale []string
	s.mu.Lock()
	s.knownConvs = live
	s.dirLoaded = true
	for convID := range s.records {
		if !live[convID] {
			stale = append(stale, convID)
		}
	}
	s.mu.Unlock()
	for _, convID := range stale {
		s.deleteConversationRecord(convID)
	}
	return nil
}

func (s *Service) OnDirectoryDelta(_ context.Context, msg *conversationsv1.WatchConversationsResponse) {
	if msg == nil {
		return
	}
	switch msg.GetKind() {
	case conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_UPSERT:
		if up := msg.GetConversation(); up != nil {
			if id := strings.TrimSpace(up.GetId()); id != "" {
				s.mu.Lock()
				s.knownConvs[id] = true
				s.mu.Unlock()
			}
		}
	case conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_REMOVE:
		if gone := strings.TrimSpace(msg.GetConversationId()); gone != "" {
			s.deleteConversationRecord(gone)
		}
	}
}

// DirectoryWatch follows WatchConversations(DirectoryOnly: true) to delete task-mode data with its conversation.
type DirectoryWatch struct {
	client Conversations
	s      *Service
}

func NewDirectoryWatch(client Conversations, s *Service) *DirectoryWatch {
	return &DirectoryWatch{client: client, s: s}
}

func (d *DirectoryWatch) Run(ctx context.Context) {
	if d.client == nil {
		return
	}
	backoff := 500 * time.Millisecond
	for ctx.Err() == nil {
		stream, err := d.client.WatchConversations(ctx, connect.NewRequest(&conversationsv1.WatchConversationsRequest{
			Target: &commonv1.NodeTarget{NodeId: "local"}, DirectoryOnly: true,
		}))
		if err == nil {
			if rerr := d.s.Reconcile(ctx); rerr != nil {
				log.Printf("[task-mode] reconcile conversations: %v", rerr)
			} else {
				backoff = 500 * time.Millisecond
			}
			for stream.Receive() {
				d.s.OnDirectoryDelta(ctx, stream.Msg())
			}
			err = stream.Err()
			_ = stream.Close()
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("[task-mode] watch conversations: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 10*time.Second)
	}
}

// StorageUsage implements storage.usage.task-mode.
type StorageUsage struct {
	storagev1connect.UnimplementedStorageUsageProviderServiceHandler
	s *Service
}

func (s *Service) StorageUsage() *StorageUsage { return &StorageUsage{s: s} }

const CategoryTaskMode = "task-mode"

func (u *StorageUsage) files() ([]struct {
	path   string
	orphan bool
}, error) {
	entries, err := os.ReadDir(u.s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	u.s.mu.Lock()
	defer u.s.mu.Unlock()
	var out []struct {
		path   string
		orphan bool
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		convID := strings.TrimSuffix(e.Name(), ".json")
		orphan := u.s.dirLoaded && !u.s.knownConvs[convID]
		out = append(out, struct {
			path   string
			orphan bool
		}{path: filepath.Join(u.s.root, e.Name()), orphan: orphan})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out, nil
}

func (u *StorageUsage) ReportStorageUsage(ctx context.Context, _ *connect.Request[storagev1.ReportStorageUsageRequest]) (*connect.Response[storagev1.ReportStorageUsageResponse], error) {
	list, err := u.files()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	paths := make([]string, len(list))
	for i, f := range list {
		paths[i] = f.path
	}
	out := &storagev1.ReportStorageUsageResponse{OwnedTopLevel: []string{filepath.Base(u.s.root)}}
	for i, r := range diskusage.Many(ctx, paths, 2) {
		if r.Err != nil {
			return nil, connect.NewError(connect.CodeInternal, r.Err)
		}
		out.Items = append(out.Items, &storagev1.StorageUsageItem{
			Category:       CategoryTaskMode,
			Path:           r.Path,
			Orphan:         list[i].orphan,
			LogicalBytes:   r.Size.Logical,
			AllocatedBytes: r.Size.Allocated,
			Files:          r.Size.Files,
		})
	}
	return connect.NewResponse(out), nil
}

func (u *StorageUsage) CleanStorageOrphans(_ context.Context, _ *connect.Request[storagev1.CleanStorageOrphansRequest]) (*connect.Response[storagev1.CleanStorageOrphansResponse], error) {
	list, err := u.files()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out := &storagev1.CleanStorageOrphansResponse{}
	for _, f := range list {
		if !f.orphan {
			continue
		}
		sz, err := diskusage.OfOrEmpty(f.path)
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		if err := os.Remove(f.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		out.Removed++
		out.FreedBytes += sz.Logical
	}
	return connect.NewResponse(out), nil
}
