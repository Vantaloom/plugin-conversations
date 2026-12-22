package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"

	"vantaloom.dev/plugins/conversations/projects/sharedrepo"
)

// Copies of the shared folder (spec 6, 13; 12-16: one per session, updated when that session's agent starts
// working — inactive sessions do not follow every commit). A session's copy is <its scratchpad>/shared. It is made
// when the session joins the project (or the first time anything needs it) and brought up to date:
//   - at the start of every turn of a non-official agent (turn context `agent.turn-context.project`, before the
//     prompt goes out);
//   - when the session starts running (directory stream; official-subscription agents get no turn context);
//   - when its agent pulls (vantaloom_project_pull).
// An update never overwrites a file changed outside the tools; such a copy simply stays where it is and the tools
// say so.

// withProject runs fn holding the project's lock (git and roster work of one project never overlap).
func (s *Service) withProject(pid string, fn func()) {
	s.mu.Lock()
	l := s.locks[pid]
	if l == nil {
		l = &sync.Mutex{}
		s.locks[pid] = l
	}
	s.mu.Unlock()
	l.Lock()
	defer l.Unlock()
	fn()
}

// scratchpadOf resolves (once) a conversation's scratchpad. Only asked for conversations that exist: resolving
// creates the session folder.
func (s *Service) scratchpadOf(ctx context.Context, convID string) (string, error) {
	s.mu.Lock()
	cached := s.scratchpads[convID]
	s.mu.Unlock()
	if cached != "" {
		return cached, nil
	}
	if s.files == nil {
		return "", errors.New("builtin.session-files is unavailable")
	}
	rCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := s.files.ResolveSession(rCtx, connect.NewRequest(&sessionfilesv1.ResolveSessionRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
	}))
	if err != nil {
		return "", fmt.Errorf("resolve the scratchpad of %s: %w", convID, err)
	}
	dir := filepath.Clean(res.Msg.GetPaths().GetScratchpad())
	if dir == "" || dir == "." {
		return "", fmt.Errorf("session files gave %s no scratchpad", convID)
	}
	s.mu.Lock()
	s.scratchpads[convID] = dir
	s.mu.Unlock()
	return dir, nil
}

// copyDirOf is where a conversation's copy is (or would be).
func (s *Service) copyDirOf(ctx context.Context, convID string) (string, error) {
	scratch, err := s.scratchpadOf(ctx, convID)
	if err != nil {
		return "", err
	}
	return filepath.Join(scratch, copyDirName), nil
}

func (s *Service) central(pid string) (*sharedrepo.Central, error) {
	return sharedrepo.OpenCentral(filepath.Join(s.projectDir(pid), centralDir))
}

// copyFor opens a conversation's copy; create makes it when missing (with the roster in it). Hold the project lock.
func (s *Service) copyFor(ctx context.Context, pid, convID string, create bool) (*sharedrepo.Copy, error) {
	dir, err := s.copyDirOf(ctx, convID)
	if err != nil {
		return nil, err
	}
	if !create {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			return nil, err
		}
	}
	c, err := s.central(pid)
	if err != nil {
		return nil, err
	}
	_, statErr := os.Stat(filepath.Join(dir, ".git"))
	cp, err := sharedrepo.OpenCopy(dir, c)
	if err != nil {
		return nil, err
	}
	if errors.Is(statErr, fs.ErrNotExist) {
		if err := writeRoster(dir, s.rosterText(pid)); err != nil {
			return nil, fmt.Errorf("write the roster into %s: %w", dir, err)
		}
	}
	return cp, nil
}

// rosterText renders the project's roster from what the plugin knows now.
func (s *Service) rosterText(pid string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[pid]
	if p == nil {
		return ""
	}
	var rows []*member
	for _, id := range p.ConversationIDs {
		if m := s.members[id]; m != nil {
			rows = append(rows, m)
		}
	}
	return renderRoster(p.Title, rows, s.nodeID)
}

// refreshRosters rewrites the roster in every copy of the project that exists (spec 10: in real time). A copy is
// never made here — a conversation being deleted must not get its folder back.
func (s *Service) refreshRosters(ctx context.Context, pid string) {
	text := s.rosterText(pid)
	if text == "" {
		return
	}
	s.mu.Lock()
	var ids []string
	for id, m := range s.members {
		if m.ProjectID == pid {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	sort.Strings(ids)
	s.withProject(pid, func() {
		for _, id := range ids {
			// Only copies this plugin has opened (their scratchpad is known): resolving a scratchpad here could
			// create the folder of a conversation being deleted or forked.
			s.mu.Lock()
			scratch := s.scratchpads[id]
			s.mu.Unlock()
			if scratch == "" {
				continue
			}
			dir := filepath.Join(scratch, copyDirName)
			if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
				continue
			}
			if err := writeRoster(dir, text); err != nil {
				log.Printf("[projects] roster in %s: %v", dir, err)
			}
		}
	})
}

// syncOnActivity brings a conversation's copy up to date because its agent is starting to work. A copy that cannot
// move without overwriting changes made outside the tools stays put (the tools tell the agent); nothing here fails
// the agent's turn.
func (s *Service) syncOnActivity(ctx context.Context, convID string) (dir string) {
	m, err := s.memberFor(ctx, convID)
	if err != nil || m == nil || !m.settled(s.nodeID) || !s.hasProject(m.ProjectID) {
		return ""
	}
	s.withProject(m.ProjectID, func() {
		cp, err := s.copyFor(ctx, m.ProjectID, convID, true)
		if err != nil {
			log.Printf("[projects] copy of the shared folder for %s: %v", convID, err)
			return
		}
		dir = cp.Dir()
		res, err := cp.Update(false)
		switch {
		case err != nil:
			log.Printf("[projects] %s: copy not updated: %v", convID, err)
		case res.Commits > 0:
			log.Printf("[projects] %s: copy updated %s → %s (%d commits)", convID, shortHash(res.From.String()), shortHash(res.To.String()), res.Commits)
		}
	})
	return dir
}

func shortHash(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}
