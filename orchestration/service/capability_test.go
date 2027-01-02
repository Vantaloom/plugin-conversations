package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// Reading is free; messaging writes (approval mode lets it through); the tools that change the user's sessions are
// SYSTEM_EXEC so the harness's policy gate asks the user in approval mode (L55).
func TestToolsAreCrossAgentAndTheirRiskSaysWhoAsks(t *testing.T) {
	f := newFixture(t, "")
	res, err := f.h.DescribeCapabilities(context.Background(), connect.NewRequest(&harnessv1.DescribeCapabilitiesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	readOnly := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY
	exec := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC
	want := map[string]harnessv1.CapabilityRiskLevel{
		"vantaloom_whoami": readOnly, "vantaloom_session_list": readOnly, "vantaloom_session_events": readOnly, "vantaloom_wait": readOnly,
		"vantaloom_session_send":    harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
		addFolderTool:               harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
		"vantaloom_session_fork":    exec,
		"vantaloom_session_create":  exec,
		"vantaloom_session_rename":  exec,
		"vantaloom_session_archive": exec,
	}
	for _, td := range res.Msg.GetTools() {
		risk, ok := want[td.GetName()]
		if !ok {
			t.Fatalf("unexpected tool %s", td.GetName())
		}
		delete(want, td.GetName())
		if !td.GetCrossAgent() {
			t.Fatalf("%s must be supplementary (mounted for every agent, also on a direct endpoint)", td.GetName())
		}
		if td.GetRiskLevel() != risk || td.GetReadOnly() != (risk == readOnly) || td.GetParallelSafe() != (risk == readOnly) {
			t.Fatalf("%s: risk %v read_only %v parallel_safe %v, want risk %v", td.GetName(), td.GetRiskLevel(), td.GetReadOnly(), td.GetParallelSafe(), risk)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing tools %v", want)
	}
}

func TestWhoamiTellsTheUnifiedIDAndParent(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-parent", "主任务"))
	me := session("conv-me", "修登录页")
	me.ParentConversationId = "conv-parent"
	me.WorkspaceRoots = []string{`D:\proj`}
	f.store.put(me)
	text, isErr := f.call(t, "conv-me", "vantaloom_whoami", "")
	if isErr {
		t.Fatal(text)
	}
	for _, s := range []string{"session_id: conv-me", "修登录页", "Claude Code", "dedicated direct endpoint", `D:\proj`, `conv-parent "主任务"`, `vantaloom_session_send (session_id: "conv-me")`} {
		if !strings.Contains(text, s) {
			t.Fatalf("whoami lacks %q:\n%s", s, text)
		}
	}
}

func TestSendDeliversAMailEnvelopeThroughTheWakeEntry(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-a", "甲"))
	f.store.put(session("conv-b", "乙"))
	text, isErr := f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","message":"**测试**一下\n第二行"}`)
	if isErr {
		t.Fatal(text)
	}
	if !strings.HasPrefix(text, "delivery: woke\n") || !strings.Contains(text, "sent_at: ") || !strings.Contains(text, "started a new turn") {
		t.Fatalf("result:\n%s", text)
	}
	calls := f.waker.callsTo("conv-a", sourceAgentMail)
	if len(calls) != 1 {
		t.Fatalf("want one agent-mail wake of conv-a, got %d", len(calls))
	}
	c := calls[0]
	if c.GetSourceLabel() != "乙" {
		t.Fatalf("source label = %q, want the sender's title", c.GetSourceLabel())
	}
	for _, s := range []string{`<message from="conv-b" title="乙" agent="Claude Code">`, "**测试**一下\n第二行\n</message>", `vantaloom_session_send (session_id: "conv-b")`, "not from your user"} {
		if !strings.Contains(c.GetText(), s) {
			t.Fatalf("envelope lacks %q:\n%s", s, c.GetText())
		}
	}

	f.waker.delivery["conv-a"] = "held"
	text, _ = f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","message":"再来"}`)
	if !strings.HasPrefix(text, "delivery: held") || !strings.Contains(text, "Do not resend") {
		t.Fatalf("held result:\n%s", text)
	}
	f.store.setState("conv-a", true, true)
	f.waker.delivery["conv-a"] = "next_step"
	text, _ = f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","message":"在等审批"}`)
	if !strings.Contains(text, "waiting for its user") {
		t.Fatalf("blocked target result:\n%s", text)
	}
}

func TestSendRefusesWhatCannotGo(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-me", "我"))
	mirror := session("conv-mirror", "镜像")
	mirror.ReadOnly = true
	f.store.put(mirror)
	remote := session("conv-remote", "别的机器")
	remote.NodeId = "mac-studio"
	f.store.put(remote)
	f.store.put(session("conv-x", "对方"))
	cases := map[string]string{
		`{"session_id":"conv-me","message":"hi"}`:           "this session (you)",
		`{"session_id":"conv-nope","message":"hi"}`:         "no session with id",
		`{"session_id":"conv-mirror","message":"hi"}`:       "read-only transcript",
		`{"session_id":"conv-remote","message":"hi"}`:       "another machine",
		`{"session_id":"conv-x"}`:                           "give a message",
		`{"message":"hi"}`:                                  "session_id is required",
		`{"session_id":"conv-x","notify_on_response":true}`: "is idle now",
	}
	for args, want := range cases {
		text, _ := f.call(t, "conv-me", "vantaloom_session_send", args)
		if !strings.Contains(text, want) {
			t.Fatalf("%s → %q, want it to say %q", args, text, want)
		}
	}
	long := strings.Repeat("长", maxMessageLength+1)
	if text, isErr := f.call(t, "conv-me", "vantaloom_session_send", fmt.Sprintf(`{"session_id":"conv-x","message":%q}`, long)); !isErr || !strings.Contains(text, "too large") {
		t.Fatalf("over-long message: %v %q", isErr, text)
	}
	if n := len(f.waker.callsTo("conv-x", sourceAgentMail)); n != 0 {
		t.Fatalf("refused sends must not deliver, got %d", n)
	}
}

func TestSendLimitStopsAPingPong(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-a", "甲"))
	f.store.put(session("conv-b", "乙"))
	for i := range maxPerPair {
		if text, isErr := f.call(t, "conv-a", "vantaloom_session_send", fmt.Sprintf(`{"session_id":"conv-b","message":"第 %d 封"}`, i+1)); isErr {
			t.Fatalf("send %d refused: %s", i+1, text)
		}
	}
	text, isErr := f.call(t, "conv-a", "vantaloom_session_send", `{"session_id":"conv-b","message":"再一封"}`)
	if !isErr || !strings.Contains(text, "loop") {
		t.Fatalf("send %d: %v %q", maxPerPair+1, isErr, text)
	}
	if text, isErr := f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","message":"反方向不受影响"}`); isErr {
		t.Fatalf("the other direction is its own pair: %s", text)
	}
}

func TestSessionListFiltersAndPages(t *testing.T) {
	f := newFixture(t, "")
	now := time.Now().UnixMilli()
	for i := range 25 {
		c := session(fmt.Sprintf("conv-%02d", i), fmt.Sprintf("任务 %d", i))
		c.UpdatedAtUnixMs = now - int64(i)*1000
		f.store.put(c)
	}
	working := f.store.get("conv-03")
	working.Running = true
	f.store.put(working)
	child := f.store.get("conv-04")
	child.ParentConversationId = "conv-00"
	f.store.put(child)

	text, _ := f.call(t, "conv-00", "vantaloom_session_list", "")
	if !strings.Contains(text, "25 sessions match (showing 1–20)") || !strings.Contains(text, `cursor "20"`) || !strings.Contains(text, "conv-00 · \"任务 0\" · Claude Code · idle") || !strings.Contains(text, "(you)") {
		t.Fatalf("first page:\n%s", text)
	}
	text, _ = f.call(t, "conv-00", "vantaloom_session_list", `{"cursor":"20"}`)
	if !strings.Contains(text, "showing 21–25") {
		t.Fatalf("second page:\n%s", text)
	}
	text, _ = f.call(t, "conv-00", "vantaloom_session_list", `{"status":"working"}`)
	if !strings.Contains(text, "1 sessions match") || !strings.Contains(text, "conv-03") {
		t.Fatalf("working filter:\n%s", text)
	}
	text, _ = f.call(t, "conv-00", "vantaloom_session_list", `{"parent_session_id":"conv-00"}`)
	if !strings.Contains(text, "conv-04") || !strings.Contains(text, "sub-agent of conv-00") {
		t.Fatalf("parent filter:\n%s", text)
	}
	text, _ = f.call(t, "conv-00", "vantaloom_session_list", `{"query":"任务 17"}`)
	if !strings.Contains(text, "conv-17") || strings.Contains(text, "conv-16") {
		t.Fatalf("query filter:\n%s", text)
	}
}

func TestSessionEventsOverviewRoundAndSearch(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-me", "我"))
	target := session("conv-t", "目标")
	target.RoundCount = 3
	f.store.put(target)
	for i := range 3 {
		rid := fmt.Sprintf("r%d", i)
		f.store.rounds["conv-t"] = append(f.store.rounds["conv-t"], &conversationsv1.RoundSummary{
			RoundId: rid, RoundIndex: uint32(i), ToolCount: 1, CommandCount: 1,
			LeadEvent:  &conversationsv1.ConversationEventItem{Id: rid + "-u", Kind: "user", Title: fmt.Sprintf("第 %d 个请求", i)},
			FinalReply: &conversationsv1.ConversationEventItem{Id: rid + "-a", Kind: "assistant", Title: fmt.Sprintf("做完了 %d", i)},
		})
		f.store.events[rid] = []*conversationsv1.ConversationEventItem{
			{Id: rid + "-t", Kind: "tool", ActionLabel: "运行", Title: "go test", Detail: fmt.Sprintf("ok package%d %s", i, strings.Repeat("x", 3000))},
		}
	}
	text, _ := f.call(t, "conv-me", "vantaloom_session_events", `{"session_id":"conv-t","limit":2}`)
	if !strings.Contains(text, "#2 round_id=r1") || !strings.Contains(text, "#3 round_id=r2") || strings.Contains(text, "round_id=r0") || !strings.Contains(text, `before_round="1"`) {
		t.Fatalf("overview:\n%s", text)
	}
	text, _ = f.call(t, "conv-me", "vantaloom_session_events", `{"session_id":"conv-t","before_round":"1"}`)
	if !strings.Contains(text, "round_id=r0") || !strings.Contains(text, "whole session") {
		t.Fatalf("older page:\n%s", text)
	}
	text, _ = f.call(t, "conv-me", "vantaloom_session_events", `{"session_id":"conv-t","action":"round","round_id":"r1"}`)
	if !strings.Contains(text, "[user] 第 1 个请求") || !strings.Contains(text, "[tool] 运行 go test") || !strings.Contains(text, "[truncated: ") || !strings.Contains(text, "[assistant] 做完了 1") {
		t.Fatalf("round:\n%s", text)
	}
	text, _ = f.call(t, "conv-me", "vantaloom_session_events", `{"session_id":"conv-t","action":"search","query":"OK package2"}`)
	if !strings.Contains(text, "round_id=r2") || strings.Contains(text, "round_id=r1 ") || !strings.Contains(text, "Scanned every round") {
		t.Fatalf("search:\n%s", text)
	}
	if text, isErr := f.call(t, "conv-me", "vantaloom_session_events", `{"session_id":"conv-t","action":"round","round_id":"nope"}`); !isErr || !strings.Contains(text, "no round") {
		t.Fatalf("unknown round: %v %q", isErr, text)
	}
}

func TestWaitEndsWhenSomethingArrives(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-me", "我"))
	f.store.queued["conv-me"] = []*conversationsv1.QueuedPromptItem{{Id: "q-old", Kind: "notice"}, {Id: "q-sched", Kind: "scheduled"}}

	text, isErr := f.call(t, "conv-me", "vantaloom_wait", `{"seconds":0.05,"reason":"test"}`)
	if isErr || !strings.Contains(text, "nothing new arrived") {
		t.Fatalf("timeout: %v %q", isErr, text)
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		f.h.OnDirectoryDelta(&conversationsv1.WatchConversationsResponse{
			Kind:           conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_QUEUE_UPDATED,
			ConversationId: "conv-me",
			Queued: []*conversationsv1.QueuedPromptItem{
				{Id: "q-old", Kind: "notice"},
				{Id: "q-new", Kind: "notice", Source: sourceAgentMail, SourceLabel: "乙"},
			},
		})
	}()
	start := time.Now()
	text, isErr = f.call(t, "conv-me", "vantaloom_wait", `{"seconds":30,"reason":"test"}`)
	if isErr || !strings.Contains(text, `a message from the session "乙"`) || time.Since(start) > 5*time.Second {
		t.Fatalf("early end: %v %q after %s", isErr, text, time.Since(start))
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := f.h.runWait(ctx, "conv-me", []byte(`{"seconds":600,"reason":"waiting for a reply"}`))
		done <- err
	}()
	hasWaiter := func() bool {
		f.h.waiters.mu.Lock()
		defer f.h.waiters.mu.Unlock()
		return len(f.h.waiters.byConv["conv-me"]) > 0
	}
	for deadline := time.Now().Add(time.Second); !hasWaiter(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("wait never registered")
		}
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "the turn was stopped") || hasWaiter() {
			t.Fatalf("stop did not release the active waiter: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("wait did not end on cancellation")
	}
	res, _ := f.h.InvokeCapabilityTool(ctx, connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{ConversationId: "conv-me", ToolName: "vantaloom_wait", ArgumentsJson: `{"seconds":30,"reason":"x"}`}))
	if !res.Msg.GetIsError() || !strings.Contains(res.Msg.GetContentText(), "cancelled") {
		t.Fatalf("cancelled wait: %q", res.Msg.GetContentText())
	}
}
