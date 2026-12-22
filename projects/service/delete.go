package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	projectsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/projects/v1"
)

// Deleting a project (spec 15, 12-16 decision): the dialog's three choices.
//   - keep / keep temporary: a new conversation folder named after the project; every conversation of the project
//     leaves it (project_id cleared) and the top-level ones go into the folder; "temporary" also marks the top-level
//     non-sub-agent ones temporary (L65: their clock starts now). Their copies of the shared folder stay in their
//     scratchpads as ordinary files.
//   - delete: the workbench has deleted the sessions the way a person deletes one (terminal prompt and all); this only
//     checks that no top-level session is left (sub-agent records left behind leave the project), then deletes.
// Then project.json goes (the project is gone) and the project's folder is removed. What cannot be removed stays as an
// orphan on the storage page and the call fails saying so.

func (s *Service) DeleteProject(ctx context.Context, req *connect.Request[projectsv1.DeleteProjectRequest]) (*connect.Response[projectsv1.DeleteProjectResponse], error) {
	pid := req.Msg.GetProjectId()
	disposition := req.Msg.GetSessions()
	switch disposition {
	case projectsv1.ProjectSessionsDisposition_PROJECT_SESSIONS_DISPOSITION_KEEP,
		projectsv1.ProjectSessionsDisposition_PROJECT_SESSIONS_DISPOSITION_KEEP_TEMPORARY,
		projectsv1.ProjectSessionsDisposition_PROJECT_SESSIONS_DISPOSITION_DELETE:
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("say what happens to the project's sessions"))
	}
	p := s.projectOf(pid)
	if p == nil {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("%w: %s", errNoSuchProject, pid))
	}
	items, err := s.listAll(ctx, pid)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("list the project's sessions: %w", err))
	}
	out := &projectsv1.DeleteProjectResponse{}
	if disposition == projectsv1.ProjectSessionsDisposition_PROJECT_SESSIONS_DISPOSITION_DELETE {
		var left []string
		for _, c := range items {
			if c.GetParentConversationId() == "" {
				left = append(left, fmt.Sprintf("%s %q", c.GetId(), c.GetTitle()))
			}
		}
		if len(left) > 0 {
			sort.Strings(left)
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("the project still has %d sessions: %s", len(left), joinLimited(left, 5)))
		}
		for _, c := range items { // sub-agent records whose session is gone
			if err := s.leaveProject(ctx, c, "", false); err != nil {
				return nil, connect.NewError(connect.CodeInternal, err)
			}
		}
	} else {
		folderID, err := s.deleteFolderFor(ctx, p)
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		temporary := disposition == projectsv1.ProjectSessionsDisposition_PROJECT_SESSIONS_DISPOSITION_KEEP_TEMPORARY
		// Top-level first: a sub-agent never ends up outside the project while its session is still in it.
		sort.SliceStable(items, func(i, j int) bool {
			return items[i].GetParentConversationId() == "" && items[j].GetParentConversationId() != ""
		})
		var failed []string
		for _, c := range items {
			top := c.GetParentConversationId() == ""
			folder := ""
			if top {
				folder = folderID
			}
			if err := s.leaveProject(ctx, c, folder, temporary && top && c.GetSubagentStatus() == "" && c.GetParentEventId() == ""); err != nil {
				failed = append(failed, fmt.Sprintf("%s: %v", c.GetId(), err))
				continue
			}
			out.ConversationIds = append(out.ConversationIds, c.GetId())
		}
		if len(failed) > 0 {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("these sessions could not leave the project (it is not deleted; try again): %s", joinLimited(failed, 5)))
		}
		out.FolderId = folderID
	}

	s.mu.Lock()
	delete(s.projects, pid)
	for id, m := range s.members {
		if m.ProjectID == pid {
			delete(s.members, id)
		}
	}
	s.mu.Unlock()
	s.markChanged()
	dir := s.projectDir(pid)
	var removeErr error
	s.withProject(pid, func() {
		if err := os.Remove(filepath.Join(dir, projectFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			removeErr = err
			return
		}
		removeErr = os.RemoveAll(dir)
	})
	log.Printf("[projects] deleted %s %q (%s, %d sessions moved out)", pid, p.Title, disposition, len(out.GetConversationIds()))
	if removeErr != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("the project is deleted but its folder %s could not be removed entirely (clean it on the storage page): %w", dir, removeErr))
	}
	return connect.NewResponse(out), nil
}

// deleteFolderFor makes (or, on a retry, reuses) the conversation folder the project's sessions move into.
func (s *Service) deleteFolderFor(ctx context.Context, p *projectRecord) (string, error) {
	res, err := s.conv.UpsertFolder(ctx, connect.NewRequest(&conversationsv1.UpsertFolderRequest{
		Meta:     &commonv1.CommandMeta{TargetNodeId: "local"},
		FolderId: p.DeletingFolderID,
		Name:     p.Title,
	}))
	if err != nil {
		return "", fmt.Errorf("create the folder %q: %w", p.Title, err)
	}
	id := res.Msg.GetFolder().GetId()
	if id == "" {
		return "", errors.New("the conversation store made no folder")
	}
	if id != p.DeletingFolderID {
		s.mu.Lock()
		if cur := s.projects[p.ID]; cur != nil {
			cur.DeletingFolderID = id
			if err := s.saveRecord(cur); err != nil {
				s.mu.Unlock()
				return "", err
			}
		}
		s.mu.Unlock()
	}
	return id, nil
}

// leaveProject takes a conversation out of its project; folder "" leaves its folder as it is.
func (s *Service) leaveProject(ctx context.Context, c *conversationsv1.ConversationItem, folder string, temporary bool) error {
	req := &conversationsv1.UpdateConversationRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: c.GetId(),
		ProjectId:      proto.String(""),
	}
	if folder != "" {
		req.FolderId = proto.String(folder)
	}
	if temporary {
		req.Temporary = proto.Bool(true)
	}
	_, err := s.conv.UpdateConversation(ctx, connect.NewRequest(req))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil // deleted meanwhile
	}
	return err
}

// setProjectTitle writes the project's new name onto one of its conversations.
func (s *Service) setProjectTitle(ctx context.Context, convID, title string) error {
	_, err := s.conv.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		ProjectTitle:   proto.String(title),
	}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil // deleted meanwhile
	}
	return err
}
