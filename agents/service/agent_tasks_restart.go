package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

// When Vantaloom ends an agent's process on purpose — the next turn needs other launch settings, tools or folders,
// the conversation was rolled back, a tool was switched off, the agent's configuration changed — the agent's own
// background tasks (G7: Claude Code's run_in_background, Codex's background terminals) end with it. Without a word
// the agent would wait for them or read their output in vain (ledger L3 G3, R11). Before the process goes the host
// asks which still run; the conversation is told with its next turn (held in the inbox, the way Vantaloom's own
// commands stopped by a restart are reported). Deleting a conversation, model probes and acp-host shutting down are
// not such restarts and say nothing.

// Why a session is restarted, in the agent's words (the notice is English like every text the agent reads).
const (
	restartForLaunch   = "this turn needed a new launch: its settings, tools or folders changed"
	restartForRollback = "the conversation was rolled back"
	restartForTools    = "the user switched one of your tools on or off"
	restartForConfig   = "your agent's configuration changed"
)

// runningAgentTasks is what the live agent still runs of its own background tasks. Bounded; an agent that does not
// know the method has none. A failed listing is logged: the restart goes on, the tasks just are not named.
func (s *managedACPSession) runningAgentTasks() []acp.AgentTaskInfo {
	s.mu.Lock()
	sid, closed := s.acpSessionID, s.closed
	s.mu.Unlock()
	if closed || sid == "" || s.peer == nil || !inboxEligible(s.conversationID) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var res acp.AgentTasksListResult
	if err := s.peer.Call(ctx, acp.MethodVantaloomTasksList, acp.AgentTasksListParams{SessionID: sid}, &res); err != nil {
		var rpcErr *acp.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != acp.CodeMethodNotFound {
			log.Printf("acp-host: list %s's background tasks before restarting it: %v", s.conversationID, err)
		}
		return nil
	}
	var out []acp.AgentTaskInfo
	for _, t := range res.Tasks {
		if t.Running {
			out = append(out, t)
		}
	}
	return out
}

// closeForRestart ends a session Vantaloom restarts on purpose and reports the agent's background tasks it took down.
func (h *Handler) closeForRestart(sess *managedACPSession, why string) {
	tasks := sess.runningAgentTasks()
	sess.closeNow()
	if len(tasks) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := h.WakeConversation(ctx, connect.NewRequest(&acphostv1.WakeConversationRequest{
		ConversationId: sess.conversationID,
		Source:         "agent-tasks-restart",
		SourceLabel:    "后台命令随智能体重启停止",
		Text:           describeTasksCutByRestart(why, tasks),
		Hold:           true,
	})); err != nil {
		log.Printf("acp-host: tell %s its background tasks were stopped: %v", sess.conversationID, err)
	}
}

func describeTasksCutByRestart(why string, tasks []acp.AgentTaskInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Vantaloom restarted you (%s). These background tasks of yours were running and are now stopped:\n", why)
	for _, t := range tasks {
		line := fmt.Sprintf("- %s `%s`", t.ID, strings.TrimSpace(t.Command))
		if p := strings.TrimSpace(t.Purpose); p != "" {
			line += " (" + p + ")"
		}
		if t.StartedAtUnixMs > 0 {
			line += ", started " + time.UnixMilli(t.StartedAtUnixMs).Format("2006-01-02 15:04:05")
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("Their output is gone with them. Re-create them if still needed.")
	return b.String()
}
