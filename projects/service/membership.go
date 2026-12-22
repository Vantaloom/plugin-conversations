package service

import (
	"context"
	"log"
	"slices"
	"sort"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

// Who is in which project. The truth is the conversation record's project_id (conversations); this plugin keeps a
// picture of it from the directory stream (OnDirectoryDelta) and a full read after every (re)connect (Reconcile),
// and from it: each project's index of top-level session ids (project.json), the rosters, and "the agent of this
// session just started working" (its copy is brought up to date).

// member is what the plugin knows of a conversation in a project.
type member struct {
	ID              string
	ProjectID       string
	Title           string
	Runtime         string
	RuntimeName     string
	Preset          string
	TrackMode       string
	NodeID          string
	WorkspaceRoots  []string
	ParentID        string
	Archived        bool
	Running         bool
	CreatedAtUnixMs int64
	// ForkStatus: a fork still being copied ("running") or broken has no session folder of its own yet — nothing may
	// create one (session-files would then refuse to copy the source's folder into it).
	ForkStatus string
}

func memberOf(c *conversationsv1.ConversationItem) *member {
	if c == nil || strings.TrimSpace(c.GetProjectId()) == "" {
		return nil
	}
	roots := slices.Clone(c.GetWorkspaceRoots())
	for _, rw := range c.GetRemoteWorkspaces() {
		if rw == nil || strings.TrimSpace(rw.GetPath()) == "" {
			continue
		}
		uri := node.FormatWorkspaceURI(rw.GetNodeId(), rw.GetPath())
		if !slices.Contains(roots, uri) {
			roots = append(roots, uri)
		}
	}
	return &member{
		ID:              c.GetId(),
		ProjectID:       strings.TrimSpace(c.GetProjectId()),
		Title:           c.GetTitle(),
		Runtime:         c.GetRuntime(),
		RuntimeName:     c.GetRuntimeName(),
		Preset:          c.GetPreset(),
		TrackMode:       c.GetTrackMode(),
		NodeID:          c.GetNodeId(),
		WorkspaceRoots:  roots,
		ParentID:        c.GetParentConversationId(),
		Archived:        c.GetArchived(),
		Running:         c.GetRunning(),
		CreatedAtUnixMs: c.GetCreatedAtUnixMs(),
		ForkStatus:      c.GetForkStatus(),
	}
}

// settled: the conversation's own session folder exists and is local — its copy may be made and written.
func (m *member) settled(selfNodeID string) bool {
	return m.ForkStatus == "" && node.IsLocal(m.NodeID, selfNodeID)
}

// topLevel: a session of its own (sub-agent sessions run under one and are not in the index or the roster).
func (m *member) topLevel() bool { return m.ParentID == "" }

// sameRosterRow: nothing the roster shows changed (a fork that finished copying counts as a change: its copy came from
// the source and needs the current roster).
func sameRosterRow(a, b *member) bool {
	return a.ForkStatus == b.ForkStatus && a.Title == b.Title && a.Runtime == b.Runtime && a.RuntimeName == b.RuntimeName && a.Preset == b.Preset &&
		a.TrackMode == b.TrackMode && a.NodeID == b.NodeID && slices.Equal(a.WorkspaceRoots, b.WorkspaceRoots) &&
		a.Archived == b.Archived && a.ParentID == b.ParentID && a.CreatedAtUnixMs == b.CreatedAtUnixMs
}

// OnDirectoryDelta takes one delta of the conversation directory stream.
func (s *Service) OnDirectoryDelta(ctx context.Context, msg *conversationsv1.WatchConversationsResponse) {
	s.dirMu.Lock()
	defer s.dirMu.Unlock()
	switch msg.GetKind() {
	case conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_UPSERT:
		if c := msg.GetConversation(); c != nil {
			s.observe(ctx, c)
		}
	case conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_REMOVE:
		s.removed(ctx, msg.GetConversationId())
	}
}

// observe applies one conversation record.
func (s *Service) observe(ctx context.Context, c *conversationsv1.ConversationItem) {
	next := memberOf(c)
	s.mu.Lock()
	prev := s.members[c.GetId()]
	if next == nil {
		delete(s.members, c.GetId())
	} else {
		s.members[c.GetId()] = next
	}
	var touched []string
	joined := ""
	if prev != nil && (next == nil || next.ProjectID != prev.ProjectID) {
		s.dropFromIndexLocked(prev.ProjectID, prev.ID)
		touched = append(touched, prev.ProjectID)
	}
	if next != nil && s.projects[next.ProjectID] != nil {
		if next.topLevel() && s.addToIndexLocked(next.ProjectID, next.ID) {
			joined = next.ID
		}
		if prev == nil || prev.ProjectID != next.ProjectID || !sameRosterRow(prev, next) {
			touched = append(touched, next.ProjectID)
		}
	}
	becameActive := next != nil && next.Running && (prev == nil || !prev.Running) && s.projects[next.ProjectID] != nil
	// A top-level session gets its copy as soon as it is settled: when it joins, or when its fork finished copying.
	needsCopy := next != nil && next.topLevel() && next.settled(s.nodeID) && s.projects[next.ProjectID] != nil &&
		(joined != "" || prev == nil || !prev.settled(s.nodeID) || prev.ProjectID != next.ProjectID)
	s.mu.Unlock()

	if needsCopy {
		s.withProject(next.ProjectID, func() {
			if _, err := s.copyFor(ctx, next.ProjectID, next.ID, true); err != nil {
				log.Printf("[projects] copy of the shared folder for %s: %v", next.ID, err)
			}
		})
	}
	for _, pid := range uniqueTrimmed(touched) {
		s.refreshRosters(ctx, pid)
	}
	if becameActive {
		s.syncOnActivity(ctx, next.ID)
	}
	if joined != "" || len(touched) > 0 {
		s.markChanged()
	}
}

// removed: a conversation was deleted.
func (s *Service) removed(ctx context.Context, id string) {
	s.mu.Lock()
	prev := s.members[id]
	delete(s.members, id)
	delete(s.scratchpads, id)
	if prev != nil {
		s.dropFromIndexLocked(prev.ProjectID, id)
	}
	s.mu.Unlock()
	if prev != nil && s.hasProject(prev.ProjectID) {
		s.refreshRosters(ctx, prev.ProjectID)
		s.markChanged()
	}
}

// addToIndexLocked appends a top-level session to its project's index (persisted); reports whether it was new.
func (s *Service) addToIndexLocked(pid, convID string) bool {
	p := s.projects[pid]
	if p == nil || slices.Contains(p.ConversationIDs, convID) {
		return false
	}
	p.ConversationIDs = append(p.ConversationIDs, convID)
	p.Revision++
	if err := s.saveRecord(p); err != nil {
		log.Printf("[projects] save %s: %v", pid, err)
	}
	return true
}

func (s *Service) dropFromIndexLocked(pid, convID string) {
	p := s.projects[pid]
	if p == nil {
		return
	}
	i := slices.Index(p.ConversationIDs, convID)
	if i < 0 {
		return
	}
	p.ConversationIDs = slices.Delete(p.ConversationIDs, i, i+1)
	p.Revision++
	if err := s.saveRecord(p); err != nil {
		log.Printf("[projects] save %s: %v", pid, err)
	}
}

// listAll reads every conversation (archived too), page by page.
func (s *Service) listAll(ctx context.Context, projectID string) ([]*conversationsv1.ConversationItem, error) {
	var out []*conversationsv1.ConversationItem
	cursor := ""
	for {
		res, err := s.conv.ListConversations(ctx, connect.NewRequest(&conversationsv1.ListConversationsRequest{
			IncludeArchived: true,
			ProjectId:       projectID,
			Page:            &commonv1.PageRequest{Limit: 2000, Cursor: cursor},
		}))
		if err != nil {
			return nil, err
		}
		out = append(out, res.Msg.GetItems()...)
		cursor = res.Msg.GetPageMeta().GetNextCursor()
		if cursor == "" {
			return out, nil
		}
	}
}

// Reconcile reads the whole directory again (at start and after the stream reconnects): members, every project's
// index (kept in join order; sessions that are gone dropped, ones it missed appended by creation time), copies for
// every top-level session, rosters.
func (s *Service) Reconcile(ctx context.Context) error {
	s.dirMu.Lock()
	defer s.dirMu.Unlock()
	items, err := s.listAll(ctx, "")
	if err != nil {
		return err
	}
	members := map[string]*member{}
	for _, c := range items {
		if m := memberOf(c); m != nil {
			members[m.ID] = m
		}
	}
	s.mu.Lock()
	s.members = members
	s.synced = true
	var pids []string
	for pid, p := range s.projects {
		pids = append(pids, pid)
		var present []*member
		for _, m := range members {
			if m.ProjectID == pid && m.topLevel() {
				present = append(present, m)
			}
		}
		sort.Slice(present, func(i, j int) bool {
			if present[i].CreatedAtUnixMs != present[j].CreatedAtUnixMs {
				return present[i].CreatedAtUnixMs < present[j].CreatedAtUnixMs
			}
			return present[i].ID < present[j].ID
		})
		next := make([]string, 0, len(present))
		for _, id := range p.ConversationIDs {
			if m := members[id]; m != nil && m.ProjectID == pid && m.topLevel() {
				next = append(next, id)
			}
		}
		for _, m := range present {
			if !slices.Contains(next, m.ID) {
				next = append(next, m.ID)
			}
		}
		if !slices.Equal(next, p.ConversationIDs) {
			p.ConversationIDs = next
			p.Revision++
			if err := s.saveRecord(p); err != nil {
				s.mu.Unlock()
				return err
			}
		}
	}
	s.mu.Unlock()
	sort.Strings(pids)
	for _, pid := range pids {
		s.withProject(pid, func() {
			for _, id := range s.indexOf(pid) {
				if m := members[id]; m == nil || !m.settled(s.nodeID) {
					continue
				}
				if _, err := s.copyFor(ctx, pid, id, true); err != nil {
					log.Printf("[projects] copy of the shared folder for %s: %v", id, err)
				}
			}
		})
		s.refreshRosters(ctx, pid)
	}
	s.markChanged()
	return nil
}

// memberFor is what the plugin knows of a conversation; one it has not seen yet is read from the store (a tool call
// can come before the directory stream delivered the conversation).
func (s *Service) memberFor(ctx context.Context, convID string) (*member, error) {
	s.mu.Lock()
	m := s.members[convID]
	s.mu.Unlock()
	if m != nil {
		return m, nil
	}
	res, err := s.conv.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{ConversationId: convID}))
	if err != nil {
		return nil, err
	}
	return memberOf(res.Msg.GetConversation()), nil
}

// knownMember answers from the plugin's picture once the directory has been read (known = false before).
func (s *Service) knownMember(convID string) (*member, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.members[convID], s.synced
}

func (s *Service) indexOf(pid string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.projects[pid]; p != nil {
		return slices.Clone(p.ConversationIDs)
	}
	return nil
}

func (s *Service) hasProject(pid string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projects[pid] != nil
}
