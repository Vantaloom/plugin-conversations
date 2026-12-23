package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/conversations/workfolder"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
)

// The folders a session may use are its user's to give. A tool that reaches beyond them (vantaloom_add_folder, the
// folders of vantaloom_session_create) asks harness, which settles it by the permission mode: folder_access.go there.

// addFolderTool is also the scope key harness knows a folder request by.
const addFolderTool = "vantaloom_add_folder"

const addFolderDescription = "Add a folder to the ones you can use in this session, when the task your user gave you needs files outside them. " +
	"It must exist; once added you can use it right away and in every later turn, and so can the sub-agents you start. Depending on the " +
	"permission mode your user is asked first, or you are asked once more whether there is a basis for it. `path`: its absolute " +
	"path; `machine`: the machine it is on, when that is not this one; `reason`: what your user asked for that needs it, in one sentence."

// approvalTrailHeader is harness's header; the trail of a folder request goes back on the tool's own answer.
const approvalTrailHeader = "X-Vantaloom-Approval-Trail"

// toolCall is one call as harness handed it over.
type toolCall struct {
	*harnessv1.InvokeCapabilityToolRequest
	trail string
}

// callerFolders are the local folders the calling session may use: those of its record, and those of this turn.
func (h *Handler) callerFolders(call *toolCall, me *conversationsv1.ConversationItem) []string {
	local, _, _ := node.PartitionWorkspaces(me.GetWorkspaceRoots(), nil, h.selfNodeID())
	return append(local, call.GetWorkspaceRoots()...)
}

// folderRequest is what harness decides on: resolved folders on one machine.
type folderRequest struct {
	Tool    string   `json:"tool"`
	Folders []string `json:"folders"`
	Machine string   `json:"machine,omitempty"`
	Reason  string   `json:"reason,omitempty"`
}

// requestFolders asks for folders the calling session may not use yet. The note is what the user added when approving.
func (h *Handler) requestFolders(ctx context.Context, call *toolCall, title string, r folderRequest) (note string, err error) {
	if h.gate == nil {
		return "", errors.New("the tool bus is unavailable: nobody can decide on this folder")
	}
	detail, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	target := r.Machine
	if target == "" {
		target = "local"
	}
	res, err := h.gate.CheckActionGrant(ctx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
		Meta:           &commonv1.CommandMeta{CommandId: call.GetToolCallId(), TargetNodeId: "local"},
		ConversationId: call.GetConversationId(),
		ScopeKey:       addFolderTool,
		Title:          title,
		Detail:         string(detail),
		RiskLevel:      harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
		ModeId:         call.GetModeId(),
		TargetNodeId:   target,
	}))
	if err != nil {
		var ce *connect.Error
		if errors.As(err, &ce) {
			call.keepTrail(ce.Meta())
		}
		return "", fmt.Errorf("ask for the folder: %w", err)
	}
	call.keepTrail(res.Header())
	if !res.Msg.GetAllowed() {
		return "", errors.New(res.Msg.GetReason())
	}
	return res.Msg.GetReason(), nil
}

func (c *toolCall) keepTrail(hdr http.Header) {
	if t := hdr.Get(approvalTrailHeader); t != "" {
		c.trail = t
	}
}

func (h *Handler) runAddFolder(ctx context.Context, call *toolCall, raw []byte) (string, error) {
	var p struct {
		Path    string `json:"path"`
		Machine string `json:"machine"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	if strings.TrimSpace(p.Reason) == "" {
		return "", errors.New("reason is required: what your user asked for that needs this folder")
	}
	path, machine, err := h.folderOnMachine(ctx, p.Path, p.Machine)
	if err != nil {
		return "", err
	}
	target, me, err := h.authorizeMachineTarget(ctx, call.GetConversationId(), machine)
	if err != nil {
		return "", err
	}
	if node.IsLocal(target, h.selfNodeID()) {
		return h.addLocalFolder(ctx, call, me, path, p.Reason)
	}
	return h.addRemoteFolder(ctx, call, me, target, path, p.Reason)
}

// folderOnMachine splits machine://<id>/<path>; naming two different machines is an error.
func (h *Handler) folderOnMachine(ctx context.Context, path, machine string) (string, string, error) {
	path, machine = strings.TrimSpace(path), strings.TrimSpace(machine)
	if path == "" {
		return "", "", errors.New("path is required")
	}
	if !strings.HasPrefix(strings.ToLower(path), "machine://") {
		return path, machine, nil
	}
	uriNode, native, _ := node.ParseWorkspaceURI(path, h.selfNodeID())
	if machine != "" {
		named, err := h.resolveMachineID(ctx, machine)
		if err != nil {
			return "", "", err
		}
		inURI, err := h.resolveMachineID(ctx, uriNode)
		if err != nil {
			return "", "", err
		}
		if !sameMachineNode(named, inURI, h.selfNodeID()) {
			return "", "", fmt.Errorf("path %q is on another machine than %q", path, machine)
		}
	}
	return native, uriNode, nil
}

const folderAddedText = "You can use it from now on, in this turn and in later ones."

func (h *Handler) addLocalFolder(ctx context.Context, call *toolCall, me *conversationsv1.ConversationItem, path, reason string) (string, error) {
	dir, err := workfolder.Resolve(path)
	if err != nil {
		return "", err
	}
	if workfolder.Within(h.callerFolders(call, me), dir) {
		return fmt.Sprintf("%s is already among the folders you can use.", dir), nil
	}
	note, err := h.requestFolders(ctx, call, "使用文件夹", folderRequest{Tool: addFolderTool, Folders: []string{dir}, Reason: reason})
	if err != nil {
		return "", err
	}
	if err := h.changeFolders(ctx, me.GetId(), func(now *conversationsv1.ConversationItem, req *conversationsv1.UpdateConversationRequest) {
		req.ReplaceWorkspaceRoots, req.WorkspaceRoots = true, slices.Clone(now.GetWorkspaceRoots())
		if !workfolder.Contains(req.WorkspaceRoots, dir) {
			req.WorkspaceRoots = append(req.WorkspaceRoots, dir)
		}
	}); err != nil {
		return "", err
	}
	return harness.AppendApprovalNote(fmt.Sprintf("added: %s\n%s", dir, folderAddedText), note), nil
}

func (h *Handler) addRemoteFolder(ctx context.Context, call *toolCall, me *conversationsv1.ConversationItem, target, path, reason string) (string, error) {
	path, readOnly, outside, err := h.remoteFolder(me, target, path)
	if err != nil {
		return "", err
	}
	if readOnly {
		// Its user mounted it like that.
		return "", fmt.Errorf("access denied: folder %q is mounted read-only on machine %q", path, target)
	}
	if !outside {
		return fmt.Sprintf("%s on machine %s is already among the folders you can use.", path, target), nil
	}
	note, err := h.requestFolders(ctx, call, "使用文件夹", folderRequest{Tool: addFolderTool, Folders: []string{path}, Machine: target, Reason: reason})
	if err != nil {
		return "", err
	}
	if err := h.changeFolders(ctx, me.GetId(), func(now *conversationsv1.ConversationItem, req *conversationsv1.UpdateConversationRequest) {
		req.ReplaceRemoteWorkspaces, req.RemoteWorkspaces = true, append(slices.Clone(now.GetRemoteWorkspaces()), &commonv1.MachinePath{NodeId: target, Path: path})
	}); err != nil {
		return "", err
	}
	return harness.AppendApprovalNote(fmt.Sprintf("added: %s on machine %s\n%s", path, target, folderAddedText), note), nil
}

// remoteFolder: path as the machine spells it (never by this machine's rules), whether the session has it read-only, and
// whether it lies outside what the session may use there. Whether it exists is checked with the request (harness).
func (h *Handler) remoteFolder(me *conversationsv1.ConversationItem, target, path string) (clean string, readOnly, outside bool, err error) {
	if !node.IsAbsAnyOS(path) {
		return "", false, false, fmt.Errorf("folder %q is not an absolute path", path)
	}
	clean = node.CleanPathAnyOS(path)
	readOnly, denied := h.authorizeRemoteMountPath(me, target, clean)
	return clean, readOnly && denied == nil, denied != nil, nil
}

// changeFolders writes the session's folders on top of the ones it has at that moment: the user may have changed them
// while the request was open.
func (h *Handler) changeFolders(ctx context.Context, id string, change func(now *conversationsv1.ConversationItem, req *conversationsv1.UpdateConversationRequest)) error {
	h.folderMu.Lock()
	defer h.folderMu.Unlock()
	now, _, err := lookupSession(ctx, h.store, id)
	if err != nil {
		return fmt.Errorf("read this session: %w", err)
	}
	req := &conversationsv1.UpdateConversationRequest{Meta: metaForNode("", h.selfNodeID()), ConversationId: id}
	change(now, req)
	if _, err := h.store.UpdateConversation(ctx, connect.NewRequest(req)); err != nil {
		return fmt.Errorf("write the folder into this session: %w", err)
	}
	return nil
}
