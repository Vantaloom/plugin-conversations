package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"connectrpc.com/connect"

	resourcesv1 "vantaloom.dev/proto/gen/vantaloom/resources/v1"
	"vantaloom.dev/proto/gen/vantaloom/resources/v1/resourcesv1connect"
	"vantaloom.dev/sdk/go/harness"
)

// ProcessOwner is the `resources.processes.acp-host` provider (L50 / L51): which processes this plugin runs for which
// conversation, for the resource watchdog to measure.
//   - every live conversation's agent process (with the bridge and everything it started: the agent's job on Windows);
//   - commands agents run through ACP terminal/create (the host's own process supervisor).
//
// A sub-agent runs as its own conversation and is reported under that conversation.
type ProcessOwner struct {
	resourcesv1connect.UnimplementedProcessOwnerServiceHandler
	h *Handler
}

func NewProcessOwner(h *Handler) *ProcessOwner { return &ProcessOwner{h: h} }

func (o *ProcessOwner) ListOwnedProcesses(context.Context, *connect.Request[resourcesv1.ListOwnedProcessesRequest]) (*connect.Response[resourcesv1.ListOwnedProcessesResponse], error) {
	out := &resourcesv1.ListOwnedProcessesResponse{}

	o.h.sessMu.Lock()
	type live struct {
		convID string
		sess   *managedACPSession
	}
	sessions := make([]live, 0, len(o.h.sessions))
	for convID, sess := range o.h.sessions {
		if sess != nil && sess.mp != nil {
			sessions = append(sessions, live{convID, sess})
		}
	}
	o.h.sessMu.Unlock()
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].convID < sessions[j].convID })

	for _, l := range sessions {
		if l.sess.isClosed() {
			continue
		}
		mp := l.sess.mp
		select {
		case <-mp.Done():
			continue
		default:
		}
		members, err := mp.MemberPIDs()
		if err != nil {
			out.Problems = append(out.Problems, fmt.Sprintf("agent of %s: list its processes: %v", l.convID, err))
		}
		label := ""
		if len(l.sess.launchCommand) > 0 {
			label = filepath.Base(l.sess.launchCommand[0])
		}
		out.Groups = append(out.Groups, &resourcesv1.OwnedProcessGroup{
			Id:             "agent:" + l.convID,
			ConversationId: l.convID,
			Kind:           resourcesv1.ProcessGroupKind_PROCESS_GROUP_KIND_AGENT,
			Label:          label,
			RootPid:        int32(mp.PID()),
			MemberPids:     int32s(members),
		})
	}

	if o.h.procSup != nil {
		running, failed := o.h.procSup.RunningProcesses()
		if failed > 0 {
			out.Problems = append(out.Problems, fmt.Sprintf("%d ACP terminal command(s): their processes could not be listed", failed))
		}
		for _, r := range running {
			out.Groups = append(out.Groups, &resourcesv1.OwnedProcessGroup{
				Id:             "acp-terminal:" + r.ShellID,
				ConversationId: r.ConversationID,
				Kind:           resourcesv1.ProcessGroupKind_PROCESS_GROUP_KIND_COMMAND,
				Label:          r.Command,
				RootPid:        int32(r.PID),
				MemberPids:     int32s(r.MemberPIDs),
				Background:     r.Background,
			})
		}
	}
	return connect.NewResponse(out), nil
}

// EndOwnedProcessGroup ends a command an agent runs through ACP terminal/create (killed) for the task manager's "end
// task" (L72). An agent is never ended here: the task manager stops its conversation instead (FailedPrecondition
// "stop-session"), so the conversation records why it stopped.
func (o *ProcessOwner) EndOwnedProcessGroup(_ context.Context, req *connect.Request[resourcesv1.EndOwnedProcessGroupRequest]) (*connect.Response[resourcesv1.EndOwnedProcessGroupResponse], error) {
	id := strings.TrimSpace(req.Msg.GetGroupId())
	switch {
	case strings.HasPrefix(id, "agent:"):
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("stop-session"))
	case strings.HasPrefix(id, "acp-terminal:"):
		if o.h.procSup == nil {
			return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no process group %q", id))
		}
		shellID := strings.TrimPrefix(id, "acp-terminal:")
		if err := o.h.procSup.Kill(shellID); err != nil {
			if errors.Is(err, harness.ErrUnknownShell) {
				return nil, connect.NewError(connect.CodeNotFound, err)
			}
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		return connect.NewResponse(&resourcesv1.EndOwnedProcessGroupResponse{Detail: "command " + shellID + " killed"}), nil
	}
	return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no process group %q", id))
}

func int32s(v []int) []int32 {
	if len(v) == 0 {
		return nil
	}
	out := make([]int32, len(v))
	for i, n := range v {
		out[i] = int32(n)
	}
	return out
}
