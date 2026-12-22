// Package service is builtin.projects (L58, docs/research/v3-roadmap-2026-12/L58-projects-should.md): projects —
// their records and templates, the index of their sessions, the shared folder (central git repository + one copy per
// session, sharedrepo), the session roster, the shared-folder tools for sessions in a project, the turn context that
// brings a copy up to date when its agent starts working, and the storage report.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	projectsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/projects/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/projects/v1/projectsv1connect"
	"vantaloom.dev/sdk/go/node"

	"vantaloom.dev/plugins/conversations/projects/sharedrepo"
)

// ListTopic carries every project (protojson of ListProjectsResponse); the kernel retracts it when the plugin stops.
const ListTopic = "projects.list"

// Marker is told when the project list changed (plugin.TopicPublisher).
type Marker interface{ Mark() }

// Options wires a Service.
type Options struct {
	DataDir       string
	NodeID        string
	Conversations Conversations
	// SessionFiles: nil = no copies (tests of the records only).
	SessionFiles SessionFiles
	Now          func() time.Time
}

// Service implements ProjectsService, the shared-folder tools, the turn context and the storage report.
type Service struct {
	projectsv1connect.UnimplementedProjectsServiceHandler

	root   string // <data>/projects
	nodeID string
	conv   Conversations
	files  SessionFiles
	now    func() time.Time

	mu          sync.Mutex
	projects    map[string]*projectRecord
	members     map[string]*member // conversations in a project, by id
	scratchpads map[string]string  // conversation id → scratchpad
	locks       map[string]*sync.Mutex
	marker      Marker
	// synced: the directory has been read once (Reconcile); members is then the whole picture.
	synced bool
	// creating: project folders being made (not orphans yet to the storage page).
	creating map[string]bool
	// dirMu serialises applying the directory (deltas and full reads).
	dirMu sync.Mutex
}

func New(opts Options) (*Service, error) {
	if opts.Conversations == nil {
		return nil, errors.New("projects: the conversations client is required")
	}
	root := filepath.Join(opts.DataDir, "projects")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	s := &Service{
		root:        root,
		nodeID:      node.NormalizeID(opts.NodeID),
		conv:        opts.Conversations,
		files:       opts.SessionFiles,
		now:         now,
		members:     map[string]*member{},
		scratchpads: map[string]string{},
		locks:       map[string]*sync.Mutex{},
		creating:    map[string]bool{},
	}
	projects, err := s.loadRecords()
	if err != nil {
		return nil, err
	}
	s.projects = projects
	return s, nil
}

// SetMarker installs who hears about changes to the project list (the topic publisher).
func (s *Service) SetMarker(m Marker) {
	s.mu.Lock()
	s.marker = m
	s.mu.Unlock()
}

func (s *Service) markChanged() {
	s.mu.Lock()
	m := s.marker
	s.mu.Unlock()
	if m != nil {
		m.Mark()
	}
}

func (s *Service) listResp() *projectsv1.ListProjectsResponse {
	return &projectsv1.ListProjectsResponse{
		Projects: s.list(),
		Resource: &commonv1.ResourceMeta{
			Revision:        1,
			UpdatedAtUnixMs: s.now().UnixMilli(),
			NodeId:          s.nodeID,
		},
	}
}

// ListPayload is the topic payload: protojson of ListProjectsResponse.
func (s *Service) ListPayload() any {
	b, err := protojson.Marshal(s.listResp())
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(b)
}

// list is every project, oldest first.
func (s *Service) list() []*projectsv1.Project {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*projectsv1.Project, 0, len(s.projects))
	for _, p := range s.projects {
		out = append(out, p.toProto(s.nodeID))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].GetCreatedAtUnixMs() != out[j].GetCreatedAtUnixMs() {
			return out[i].GetCreatedAtUnixMs() < out[j].GetCreatedAtUnixMs()
		}
		return out[i].GetId() < out[j].GetId()
	})
	return out
}

func (s *Service) ListProjects(context.Context, *connect.Request[projectsv1.ListProjectsRequest]) (*connect.Response[projectsv1.ListProjectsResponse], error) {
	return connect.NewResponse(s.listResp()), nil
}

func (s *Service) CreateProject(_ context.Context, req *connect.Request[projectsv1.CreateProjectRequest]) (*connect.Response[projectsv1.CreateProjectResponse], error) {
	title, err := cleanTitle(req.Msg.GetTitle())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	tmpl, err := templateFromProto(req.Msg.GetTemplate())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	now := s.now()
	p := &projectRecord{
		ID:              newProjectID(),
		Title:           title,
		Template:        tmpl,
		ConversationIDs: []string{},
		CreatedAtUnixMs: now.UnixMilli(),
		UpdatedAtUnixMs: now.UnixMilli(),
		Revision:        1,
		OwnerNodeID:     s.nodeID,
	}
	dir := s.projectDir(p.ID)
	s.mu.Lock()
	s.creating[p.ID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.creating, p.ID)
		s.mu.Unlock()
	}()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	// The record is written last: a folder without it is not a project (a creation cut short).
	if _, err := sharedrepo.InitCentral(filepath.Join(dir, centralDir), now); err != nil {
		_ = os.RemoveAll(dir)
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := s.saveRecord(p); err != nil {
		_ = os.RemoveAll(dir)
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	s.mu.Lock()
	s.projects[p.ID] = p
	out := p.toProto(s.nodeID)
	s.mu.Unlock()
	log.Printf("[projects] created %s %q", p.ID, p.Title)
	s.markChanged()
	return connect.NewResponse(&projectsv1.CreateProjectResponse{Project: out}), nil
}

func (s *Service) UpdateProject(ctx context.Context, req *connect.Request[projectsv1.UpdateProjectRequest]) (*connect.Response[projectsv1.UpdateProjectResponse], error) {
	msg := req.Msg
	var title string
	if msg.Title != nil {
		t, err := cleanTitle(msg.GetTitle())
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}
		title = t
	}
	var tmpl *templateRecord
	if msg.GetTemplate() != nil {
		t, err := templateFromProto(msg.GetTemplate())
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}
		tmpl = &t
	}
	s.mu.Lock()
	p := s.projects[msg.GetProjectId()]
	if p == nil {
		s.mu.Unlock()
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("%w: %s", errNoSuchProject, msg.GetProjectId()))
	}
	if want := msg.GetExpectedRevision(); want != 0 && want != p.Revision {
		s.mu.Unlock()
		return nil, connect.NewError(connect.CodeAborted, fmt.Errorf("project %s changed meanwhile (revision %d, not %d)", p.ID, p.Revision, want))
	}
	next := p.clone()
	renamed := msg.Title != nil && title != p.Title
	if renamed {
		next.Title = title
	}
	if tmpl != nil {
		next.Template = *tmpl
	}
	if msg.Pinned != nil {
		next.Pinned = msg.GetPinned()
	}
	next.Revision++
	next.UpdatedAtUnixMs = s.now().UnixMilli()
	if err := s.saveRecord(next); err != nil {
		s.mu.Unlock()
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	s.projects[p.ID] = next
	out := next.toProto(s.nodeID)
	var members []string
	for id, m := range s.members {
		if m.ProjectID == p.ID {
			members = append(members, id)
		}
	}
	s.mu.Unlock()
	s.markChanged()
	if renamed {
		// Every conversation record of the project carries the project's name.
		sort.Strings(members)
		var failed []string
		for _, id := range members {
			if err := s.setProjectTitle(ctx, id, title); err != nil {
				failed = append(failed, fmt.Sprintf("%s: %v", id, err))
			}
		}
		s.refreshRosters(ctx, p.ID)
		if len(failed) > 0 {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("renamed, but these sessions still carry the old name: %s", joinLimited(failed, 5)))
		}
	}
	return connect.NewResponse(&projectsv1.UpdateProjectResponse{Project: out}), nil
}

func joinLimited(items []string, n int) string {
	if len(items) <= n {
		return fmt.Sprint(items)
	}
	return fmt.Sprintf("%v (+%d more)", items[:n], len(items)-n)
}

// projectOf is a copy of a project's record (nil = none).
func (s *Service) projectOf(pid string) *projectRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.projects[pid]; p != nil {
		return p.clone()
	}
	return nil
}

// indexHas reports whether a top-level session is in the project's index.
func (s *Service) indexHas(pid, convID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[pid]
	return p != nil && slices.Contains(p.ConversationIDs, convID)
}
