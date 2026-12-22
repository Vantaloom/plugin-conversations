package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/sdk/go/node"
)

const whoamiDescription = "Your identity in Vantaloom: your unified session id — the address other sessions use to message you " +
	"(vantaloom_session_send), and the answer when your user asks for your session id — plus your machine, authorized accessible_machines, " +
	"title, agent, connection mode, model, workspace folders, and your parent session if you are a sub-agent."

func (h *Handler) runWhoami(ctx context.Context, caller string) (string, error) {
	me, _, err := lookupSession(ctx, h.store, caller)
	if err != nil {
		return "", fmt.Errorf("read this session: %w", err)
	}
	selfID := h.selfNodeID()
	remoteMachines := h.callerAuthorizedRemoteMachines(me)

	var b strings.Builder
	fmt.Fprintf(&b, "session_id: %s\n", me.GetId())
	fmt.Fprintf(&b, "machine: %s\n", selfID)
	if h.loom != nil {
		lCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		if snap, lErr := h.loom.GetFleetSnapshot(lCtx, connect.NewRequest(&loomnetv1.GetFleetSnapshotRequest{})); lErr == nil {
			if selfNode := node.FindSelfMachine(snap.Msg.GetSnapshot().GetMachines(), selfID); selfNode != nil {
				if friendly := strings.TrimSpace(selfNode.GetName()); friendly != "" {
					fmt.Fprintf(&b, "machine_name: %s\n", friendly)
				}
			}
		}
		cancel()
	}
	if len(remoteMachines) > 0 {
		fmt.Fprintf(&b, "accessible_machines: %s\n", strings.Join(remoteMachines, ", "))
		b.WriteString("vtl_cli: vtl machine list | vtl exec -m <machine> -- <cmd> | vtl fs read|write|edit|ls|glob|grep|stat|cp -m <machine> ...\n")
	} else {
		b.WriteString("accessible_machines: none (this machine only)\n")
	}
	fmt.Fprintf(&b, "link: %s\n", sessionLink(me.GetId()))
	fmt.Fprintf(&b, "title: %s\n", titleOf(me))
	fmt.Fprintf(&b, "agent: %s\n", agentName(me))
	fmt.Fprintf(&b, "connection: %s\n", connectionName(me.GetTrackMode()))
	if m := strings.TrimSpace(me.GetActiveModelId()); m != "" {
		fmt.Fprintf(&b, "model: %s\n", m)
	}

	var folders []string
	folders = append(folders, me.GetWorkspaceRoots()...)
	for _, rm := range me.GetRemoteWorkspaces() {
		if rm == nil || strings.TrimSpace(rm.GetPath()) == "" {
			continue
		}
		uri := node.FormatWorkspaceURI(rm.GetNodeId(), rm.GetPath())
		if rm.GetReadOnly() {
			uri += " (read-only)"
		}
		folders = append(folders, uri)
	}
	if len(folders) > 0 {
		fmt.Fprintf(&b, "folders: %s\n", strings.Join(folders, "; "))
	} else {
		b.WriteString("folders: none selected (you work in your scratchpad)\n")
	}
	if p := strings.TrimSpace(me.GetParentConversationId()); p != "" {
		parentNode := strings.TrimSpace(me.GetParentNodeId())
		parentTitle := p
		if pc, _, err := h.lookupSessionOnNode(ctx, parentNode, p); err == nil {
			parentTitle = titleOf(pc)
		}
		if parentNode != "" && !node.IsLocal(parentNode, selfID) {
			fmt.Fprintf(&b, "parent_session: %s %q on machine %s (you are its sub-agent)\n", p, parentTitle, parentNode)
		} else {
			fmt.Fprintf(&b, "parent_session: %s %q (you are its sub-agent)\n", p, parentTitle)
		}
	}
	fmt.Fprintf(&b, "Other sessions reach you with vantaloom_session_send (session_id: %q).", me.GetId())
	return b.String(), nil
}
