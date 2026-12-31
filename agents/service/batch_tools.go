package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"vantaloom.dev/sdk/go/acp"
)

func batchTools(prefix string, disabled map[string]bool, child bool) []acp.ToolSpec {
	var out []acp.ToolSpec
	offer := func(action, desc, schema string) {
		name := prefix + "_" + action
		if !disabled[name] {
			out = append(out, acp.ToolSpec{Name: name, Description: desc, InputSchema: json.RawMessage(schema)})
		}
	}
	if child {
		offer("report", "Send a blocking question or a final report to the caller. Finish the turn after a final report.", `{"type":"object","required":["message","final"],"properties":{"message":{"type":"string"},"final":{"type":"boolean"}}}`)
		return out
	}
	offer("dispatch", "Start background tasks together. Shared fields are defaults. Reports arrive automatically. Never poll.", `{"type":"object","required":["tasks"],"properties":{"machine":{"type":"string"},"model":{"type":"string"},"folders":{"type":"array","items":{"type":"string"}},"tasks":{"type":"array","minItems":1,"maxItems":32,"items":{"type":"object","required":["prompt"],"properties":{"prompt":{"type":"string"},"description":{"type":"string"},"model":{"type":"string"},"effort":{"type":"string"},"machine":{"type":"string"},"folders":{"type":"array","items":{"type":"string"}}}}}}}`)
	offer("manage", "Send one instruction to several children or mix send, stop and result operations. Pending receipts are tracked automatically.", `{"type":"object","required":["operations"],"properties":{"operations":{"type":"array","items":{"type":"object","required":["action","targets"],"properties":{"action":{"enum":["send","stop","result"]},"targets":{"type":"array","items":{"type":"string"}},"message":{"type":"string"}}}}}}`)
	offer("status", "On request only. Check child results or exceptions, not routine progress.", `{"type":"object","properties":{"batch":{"type":"string"},"targets":{"type":"array","items":{"type":"string"}},"cursor":{"type":"integer","minimum":0}}}`)
	return out
}

type batchInput struct {
	Tasks                          []acp.SubagentRunParams
	Machine, Model, Message, Batch string
	Folders, Targets               []string
	Cursor                         int
	Final                          bool
	Operations                     []struct {
		Action, Message string
		Targets         []string
	}
}

type batchItem struct {
	Target string `json:"target,omitempty"`
	State  string `json:"state"`
	Result any    `json:"result,omitempty"`
}

type batchJob struct {
	target  string
	execute func(context.Context) (any, error)
}

func batchResult(value any) (acp.ToolCallResult, error) {
	raw, err := json.Marshal(value)
	return acp.ToolCallResult{Content: []acp.ContentBlock{{Type: "text", Text: string(raw)}}}, err
}

func (h *Handler) invokeBatch(ctx context.Context, tc acp.ToolCallContext, action string, raw json.RawMessage) (acp.ToolCallResult, error) {
	var in batchInput
	s := h.liveSession(tc.ConversationID)
	if s == nil || s.mcpServerID != tc.ServerID || json.Unmarshal(raw, &in) != nil {
		return acp.ToolCallResult{}, errors.New("invalid batch or inactive session")
	}
	child := h.ensureSubagentRec(ctx, tc.ConversationID) != nil
	if child != (action == "report") {
		return acp.ToolCallResult{}, errors.New("operation unavailable for this role")
	}
	if child {
		if in.Final {
			payload, _ := json.Marshal(acp.SubagentFinishParams{Result: in.Message})
			_, err := s.handleSubagentFinish(ctx, payload)
			if err != nil {
				return acp.ToolCallResult{}, err
			}
			return batchResult("Report recorded. End this turn now.")
		}
		payload, _ := json.Marshal(acp.AgentMessageParams{To: "parent", Message: in.Message})
		result, err := s.handleAgentMessage(ctx, payload)
		if err != nil {
			return acp.ToolCallResult{}, err
		}
		return batchResult(result)
	}
	var jobs []batchJob
	switch action {
	case "dispatch":
		if len(in.Tasks) == 0 || len(in.Tasks) > 32 || tc.ToolCallID == "" {
			return acp.ToolCallResult{}, errors.New("expected a running tool call and up to 32 tasks")
		}
		for index, task := range in.Tasks {
			task.ToolCallID = tc.ToolCallID
			task.Background = true
			task.Machine = firstNonBlank(task.Machine, in.Machine)
			task.Model = firstNonBlank(task.Model, in.Model)
			if task.Folders == nil {
				task.Folders = in.Folders
			}
			payload, _ := json.Marshal(task)
			jobs = append(jobs, batchJob{fmt.Sprintf("%s/%d", tc.ToolCallID, index+1), func(ctx context.Context) (any, error) {
				return s.handleSubagentRun(ctx, payload)
			}})
		}
	case "manage":
		for _, op := range in.Operations {
			switch op.Action {
			case "send":
				if strings.TrimSpace(op.Message) == "" {
					return acp.ToolCallResult{}, errors.New("empty message")
				}
			case "stop", "result":
			default:
				return acp.ToolCallResult{}, errors.New("unknown operation")
			}
			for _, target := range op.Targets {
				if len(jobs) >= 64 {
					return acp.ToolCallResult{}, errors.New("too many targets")
				}
				rec, err := h.findChild(ctx, tc.ConversationID, target)
				if err != nil {
					return acp.ToolCallResult{}, err
				}
				jobs = append(jobs, h.childOperation(rec, op.Action, op.Message))
			}
		}
	case "status":
		rows := []acp.SubagentRunResult{}
		for _, rec := range h.managedChildren(tc.ConversationID) {
			if in.Batch != "" && in.Batch != rec.parentEventID {
				continue
			}
			if len(in.Targets) > 0 && !slices.Contains(in.Targets, rec.childID) {
				continue
			}
			rows = append(rows, h.childSnapshot(rec))
		}
		slices.SortFunc(rows, func(x, y acp.SubagentRunResult) int {
			if priority := childPriority(x.Status) - childPriority(y.Status); priority != 0 {
				return priority
			}
			return strings.Compare(x.ConversationID, y.ConversationID)
		})
		start := min(max(in.Cursor, 0), len(rows))
		end := min(start+32, len(rows))
		return batchResult(map[string]any{"items": rows[start:end], "cursor": end, "more": end < len(rows)})
	default:
		return acp.ToolCallResult{}, errors.New("unknown operation")
	}
	if len(jobs) == 0 {
		return acp.ToolCallResult{}, errors.New("empty batch")
	}
	batch := tc.ToolCallID
	if batch == "" {
		batch = rand.Text()
	}
	if action == "dispatch" {
		s.mu.Lock()
		if turn := s.activeTurn; turn != nil {
			if tool := turn.openTools[tc.ToolCallID]; tool != nil {
				batch = tool.eventID
			}
		}
		s.mu.Unlock()
	}
	return h.runBatch(ctx, tc.ConversationID, batch, jobs)
}

func (h *Handler) childOperation(rec *subagentRec, action, message string) batchJob {
	return batchJob{rec.childID, func(ctx context.Context) (any, error) {
		switch action {
		case "stop":
			return "stop requested", h.stopSubagent(rec, "Stopped by caller")
		case "send":
			return h.messageChild(rec, message)
		case "result":
			snapshot := h.childSnapshot(rec)
			if subagentEnded(snapshot.Status) && snapshot.Report == "" && h.convClient != nil {
				snapshot.Report, snapshot.Note = h.readRemoteChildFinalReply(ctx, firstNonBlank(snapshot.Machine, "local"), snapshot.ConversationID, snapshot.Status)
			}
			return snapshot, nil
		default:
			return nil, errors.New("unknown operation")
		}
	}}
}

func (h *Handler) childSnapshot(rec *subagentRec) acp.SubagentRunResult {
	h.subagents.mu.Lock()
	defer h.subagents.mu.Unlock()
	return acp.SubagentRunResult{ConversationID: rec.childID, Name: rec.name, Machine: rec.childNode, Status: rec.status, Report: rec.lastOutcome.report, Note: rec.lastOutcome.note}
}

func childPriority(status string) int {
	switch status {
	case subagentFailed, "blocked", "offline":
		return 0
	case subagentWaiting:
		return 1
	case subagentRunning:
		return 3
	default:
		return 2
	}
}

// One completion channel per target serializes its operations. No external work holds a session lock.
func (h *Handler) runBatch(ctx context.Context, parent, batch string, jobs []batchJob) (acp.ToolCallResult, error) {
	type completion struct {
		index int
		item  batchItem
	}
	done := make(chan completion, len(jobs))
	jobCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	stop := func() bool { return true }
	if h.batchContext != nil {
		stop = context.AfterFunc(h.batchContext, cancel)
	}
	finish := func() { stop(); cancel() }
	rows := make([]batchItem, len(jobs))
	for i, job := range jobs {
		rows[i] = batchItem{Target: job.target, State: "pending"}
		key := [2]string{parent, job.target}
		next := make(chan struct{})
		prev, waiting := h.batchTails.Swap(key, next)
		go func(i int, job batchJob) {
			defer h.batchTails.CompareAndDelete(key, next)
			defer close(next)
			if waiting {
				<-prev.(chan struct{})
			}
			if jobCtx.Err() != nil {
				done <- completion{i, batchItem{Target: job.target, State: "failed", Result: "Expired before dispatch"}}
				return
			}
			result, err := job.execute(jobCtx)
			item := batchItem{Target: job.target, State: "accepted", Result: result}
			if err != nil {
				item.State = "unknown"
				item.Result = err.Error()
			}
			if child, ok := result.(*acp.SubagentRunResult); ok && child != nil && err == nil {
				item.Target = child.ConversationID
				item.State = child.Status
			} else if delivery, ok := result.(string); ok && err == nil {
				item.State = delivery
			}
			done <- completion{i, item}
		}(i, job)
	}
	deadline := time.NewTimer(600 * time.Millisecond)
	defer deadline.Stop()
	remaining := len(jobs)
	for remaining > 0 {
		select {
		case update := <-done:
			rows[update.index] = update.item
			remaining--
		case <-deadline.C:
			go func(count int) {
				defer finish()
				var notices []batchItem
				for range count {
					update := <-done
					switch update.item.State {
					case "failed", "unknown", "stopped", "stop requested", "accepted":
						notices = append(notices, update.item)
					default:
						if _, started := update.item.Result.(*acp.SubagentRunResult); started {
							notices = append(notices, update.item)
						}
					}
				}
				if len(notices) > 0 && (h.batchContext == nil || h.batchContext.Err() == nil) {
					body, _ := json.Marshal(map[string]any{"batch": batch, "items": notices, "next": "Late receipts. Do not resend. Final reports arrive automatically."})
					if _, err := h.trackedMail(parent, "", parent, "subagent-mail", batch, string(body)); err != nil {
						log.Print("[acp-host] batch report unconfirmed")
					}
				}
			}(remaining)
			return batchResponse(batch, rows)
		}
	}
	finish()
	return batchResponse(batch, rows)
}

func batchResponse(batch string, rows []batchItem) (acp.ToolCallResult, error) {
	return batchResult(map[string]any{"batch": batch, "items": rows, "next": "Do not poll or resend. Background tasks report blockers, failures and completion automatically. Continue independent work or end this turn."})
}
