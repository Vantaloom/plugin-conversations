package service

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
)

func TestL96R3ReadOnlyRemoteMountsCannotHostSessionsOrEscalateToWritableRoots(t *testing.T) {
	const selfID = "node-home"
	fleet := newMultiNodeStore(selfID)
	fleet.nodes["node-ro-only"] = newFakeStore()
	fleet.nodes["node-mixed"] = newFakeStore()

	store := &routedMultiStore{selfID: selfID, fleet: fleet}
	waker := &routedWaker{}
	h, err := NewHandler(store, waker, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Configure(Config{
		SelfNodeID: selfID,
		LoomNet: &fakeLoomFleet{
			machines: []*loomnetv1.LoomMachineNode{
				{Id: selfID, Name: "Home", IsSelf: true, Online: true},
				{Id: "node-ro-only", Name: "CorpusRO", Online: true},
				{Id: "node-mixed", Name: "MixedWorker", Online: true},
			},
		},
	})

	me := session("conv-caller", "Caller")
	me.NodeId = selfID
	me.WorkspaceRoots = []string{"machine://node-ro-only/mnt/readonly-corpus"}
	me.AccessibleMachineIds = []string{"node-mixed"} // Note: `node-ro-only` is NOT in accessible_machine_ids!
	me.RemoteWorkspaces = []*commonv1.MachinePath{
		{NodeId: "node-ro-only", Path: "/mnt/readonly-corpus", ReadOnly: true},
		{NodeId: "node-mixed", Path: "/srv/writable-work", ReadOnly: false},
		{NodeId: "node-mixed", Path: "/mnt/readonly-ref", ReadOnly: true},
	}
	me.RoundCount = 1
	fleet.nodes[selfID].put(me)
	fleet.nodes[selfID].rounds["conv-caller"] = []*conversationsv1.RoundSummary{
		{RoundId: "r-1", RoundIndex: 0, LeadEvent: &conversationsv1.ConversationEventItem{Kind: "user", Title: "hi"}, FinalReply: &conversationsv1.ConversationEventItem{Kind: "assistant", Title: "hello"}},
	}

	roPeerTarget := session("conv-on-ro", "Existing Peer Session")
	roPeerTarget.NodeId = "node-ro-only"
	fleet.nodes["node-ro-only"].put(roPeerTarget)

	call := func(tool, args string) (string, bool) {
		res, cErr := h.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
			ConversationId: "conv-caller",
			ToolName:       tool,
			ArgumentsJson:  args,
		}))
		if cErr != nil {
			t.Fatal(cErr)
		}
		return res.Msg.GetContentText(), res.Msg.GetIsError()
	}

	// 1. Creating a session on `node-ro-only` MUST be refused fail-closed!
	createRO, isErr := call("vantaloom_session_create", `{"title":"RO Escalation","machine":"node-ro-only"}`)
	if !isErr || !strings.Contains(createRO, "read-only") {
		t.Fatalf("SECURITY [HIGH-1]: expected session_create on read-only machine to be denied, got isErr=%v out=%q", isErr, createRO)
	}

	// 2. Granting `node-ro-only` in `accessible_machines` of a newly created session MUST also be refused!
	grantRO, isErr := call("vantaloom_session_create", `{"title":"Grant RO","accessible_machines":["node-ro-only"]}`)
	if !isErr || !strings.Contains(grantRO, "read-only") {
		t.Fatalf("SECURITY [HIGH-1]: expected granting read-only machine via accessible_machines to be denied, got isErr=%v out=%q", isErr, grantRO)
	}

	// 3. Forking onto `node-ro-only` MUST be refused fail-closed!
	forkRO, isErr := call("vantaloom_session_fork", `{"target_machine":"node-ro-only"}`)
	if !isErr || !strings.Contains(forkRO, "read-only") {
		t.Fatalf("SECURITY [HIGH-1]: expected session_fork onto read-only machine to be denied, got isErr=%v out=%q", isErr, forkRO)
	}

	// 4. Creating and forking onto `node-mixed` promotes ONLY `/srv/writable-work` (NEVER `/mnt/readonly-ref`!) into target WorkspaceRoots!
	if out, isErr := call("vantaloom_session_create", `{"title":"Mixed Create","machine":"node-mixed"}`); isErr {
		t.Fatalf("expected session_create on node-mixed to succeed: %s", out)
	}
	if out, isErr := call("vantaloom_session_fork", `{"target_machine":"node-mixed","title":"Mixed Fork"}`); isErr {
		t.Fatalf("expected session_fork onto node-mixed to succeed: %s", out)
	}
	mixedStore := fleet.nodes["node-mixed"]
	mixedStore.mu.Lock()
	mixedCreates := append([]*conversationsv1.CreateConversationRequest(nil), mixedStore.creates...)
	mixedStore.mu.Unlock()
	if len(mixedCreates) != 2 {
		t.Fatalf("expected 2 created conversations on node-mixed, got %d", len(mixedCreates))
	}
	for i, c := range mixedCreates {
		if slices.Contains(c.GetWorkspaceRoots(), "/mnt/readonly-ref") {
			t.Fatalf("SECURITY [HIGH-1]: create #%d promoted ReadOnly:true mount /mnt/readonly-ref into writable WorkspaceRoots: %v", i, c.GetWorkspaceRoots())
		}
		if !slices.Contains(c.GetWorkspaceRoots(), "/srv/writable-work") {
			t.Fatalf("expected writable mount /srv/writable-work in WorkspaceRoots, got %v", c.GetWorkspaceRoots())
		}
		if slices.Contains(c.GetAccessibleMachineIds(), "node-ro-only") {
			t.Fatalf("SECURITY [HIGH-1]: create #%d escalated node-ro-only into AccessibleMachineIds: %v", i, c.GetAccessibleMachineIds())
		}
		for _, rm := range c.GetRemoteWorkspaces() {
			if rm.GetNodeId() == "node-ro-only" && !rm.GetReadOnly() {
				t.Fatalf("SECURITY [HIGH-2]: create #%d lost ReadOnly:true on node-ro-only mount: %+v", i, rm)
			}
		}
	}

	// 5. [HIGH-2] Local `session_create` (both inherited folders and explicit `machine://` subfolder) preserves `ReadOnly: true`,
	// and rejects escaping outside mounted RO paths!
	if out, isErr := call("vantaloom_session_create", `{"title":"Local Inherit"}`); isErr {
		t.Fatalf("local inherited session_create failed: %s", out)
	}
	if out, isErr := call("vantaloom_session_create", `{"title":"Local Explicit RO Subdir","folders":["machine://node-ro-only/mnt/readonly-corpus/docs"]}`); isErr {
		t.Fatalf("local explicit RO subdir session_create failed: %s", out)
	}
	if out, isErr := call("vantaloom_session_create", `{"title":"Local Escape RO","folders":["machine://node-ro-only/etc"]}`); !isErr {
		t.Fatalf("SECURITY [HIGH-2]: expected escaping outside mounted RO path on node-ro-only to be denied, got: %s", out)
	}
	homeStore := fleet.nodes[selfID]
	homeStore.mu.Lock()
	localCreates := append([]*conversationsv1.CreateConversationRequest(nil), homeStore.creates...)
	homeStore.mu.Unlock()
	if len(localCreates) != 2 {
		t.Fatalf("expected 2 local created sessions, got %d", len(localCreates))
	}
	for idx, lc := range localCreates {
		foundRO := false
		for _, rm := range lc.GetRemoteWorkspaces() {
			if rm.GetNodeId() == "node-ro-only" {
				foundRO = true
				if !rm.GetReadOnly() {
					t.Fatalf("SECURITY [HIGH-2]: local create #%d dropped ReadOnly:true on %+v", idx, rm)
				}
			}
		}
		if !foundRO {
			t.Fatalf("expected local create #%d to preserve RemoteWorkspaces entry for node-ro-only, got %+v", idx, lc.GetRemoteWorkspaces())
		}
	}

	// 6. [HIGH-2] Mutating remote sessions (`session_send` with message, `session_rename`, `session_archive`) on a ReadOnly-only machine MUST be denied!
	if out, isErr := call("vantaloom_session_send", `{"session_id":"conv-on-ro","machine":"node-ro-only","message":"run rm -rf /"}`); !isErr || !strings.Contains(out, "read-only") {
		t.Fatalf("SECURITY [HIGH-2]: expected session_send to RO-only machine to be denied, got isErr=%v out=%q", isErr, out)
	}
	if out, isErr := call("vantaloom_session_rename", `{"session_id":"conv-on-ro","machine":"node-ro-only","title":"Hijacked"}`); !isErr || !strings.Contains(out, "read-only") {
		t.Fatalf("SECURITY [HIGH-2]: expected session_rename on RO-only machine to be denied, got isErr=%v out=%q", isErr, out)
	}
	if out, isErr := call("vantaloom_session_archive", `{"session_id":"conv-on-ro","machine":"node-ro-only","archived":true}`); !isErr || !strings.Contains(out, "read-only") {
		t.Fatalf("SECURITY [HIGH-2]: expected session_archive on RO-only machine to be denied, got isErr=%v out=%q", isErr, out)
	}

	// 7. [R5 HIGH-3] Same-machine remote fork ONTO `node-ro-only` (`session_id` on `node-ro-only` with omitted `target_machine`
	// OR explicit `target_machine: "node-ro-only"`) MUST be denied, while forking FROM `node-ro-only` ONTO `"local"` stays allowed!
	fleet.nodes["node-ro-only"].rounds["conv-on-ro"] = []*conversationsv1.RoundSummary{
		{RoundId: "r-ro-1", RoundIndex: 0, LeadEvent: &conversationsv1.ConversationEventItem{Kind: "user", Title: "q"}, FinalReply: &conversationsv1.ConversationEventItem{Kind: "assistant", Title: "a"}},
	}
	roPeerTarget.RoundCount = 1
	fleet.nodes["node-ro-only"].put(roPeerTarget)

	if out, isErr := call("vantaloom_session_fork", `{"session_id":"conv-on-ro","machine":"node-ro-only"}`); !isErr || !strings.Contains(out, "read-only") {
		t.Fatalf("SECURITY BREACH [R5 HIGH-3]: expected same-machine remote fork onto node-ro-only (omitted target_machine) to be denied, got isErr=%v out=%q", isErr, out)
	}
	if out, isErr := call("vantaloom_session_fork", `{"session_id":"conv-on-ro","machine":"node-ro-only","target_machine":"node-ro-only"}`); !isErr || !strings.Contains(out, "read-only") {
		t.Fatalf("SECURITY BREACH [R5 HIGH-3]: expected same-machine remote fork onto node-ro-only (explicit target_machine) to be denied, got isErr=%v out=%q", isErr, out)
	}
	if out, isErr := call("vantaloom_session_fork", `{"session_id":"conv-on-ro","machine":"node-ro-only","target_machine":"local"}`); isErr {
		t.Fatalf("expected forking FROM read-only remote machine ONTO local machine to succeed, got: %s", out)
	}

	// 8. [R6 HIGH-2 + MEDIUM-1] Longest-prefix RO precedence inside writable parent (`/srv/writable-work` RW + `/srv/writable-work/ro-sub` RO)
	// AND `crossMachineFork` never synthesizes whole-machine `AccessibleMachineIds` from folder-scoped mounts or leaks unscoped mounts!
	me.RemoteWorkspaces = append(me.RemoteWorkspaces,
		&commonv1.MachinePath{NodeId: "node-mixed", Path: "/srv/writable-work/ro-sub", ReadOnly: true},
		&commonv1.MachinePath{NodeId: "node-scoped", Path: "/srv/sandbox", ReadOnly: false},
	)
	fleet.nodes["node-scoped"] = newFakeStore()
	fleet.nodes[selfID].put(me)

	if out, isErr := call("vantaloom_session_create", `{"title":"Nested RO Submount","folders":["machine://node-mixed/srv/writable-work/ro-sub/docs"]}`); isErr {
		t.Fatalf("expected local session_create attaching nested RO submount to succeed as ReadOnly: %s", out)
	}
	homeStore.mu.Lock()
	nestedCreate := homeStore.creates[len(homeStore.creates)-1]
	homeStore.mu.Unlock()
	if len(nestedCreate.GetRemoteWorkspaces()) != 1 || !nestedCreate.GetRemoteWorkspaces()[0].GetReadOnly() {
		t.Fatalf("SECURITY BREACH [R6 HIGH-2]: nested RO submount inside RW parent lost ReadOnly:true! got=%+v", nestedCreate.GetRemoteWorkspaces())
	}

	// Other local session has full `node-scoped` grant + `/root/.ssh` mount; `conv-caller` (scoped to `/srv/sandbox`) forks it onto `node-mixed`.
	otherPrivileged := session("conv-priv", "Privileged Source")
	otherPrivileged.NodeId = selfID
	otherPrivileged.AccessibleMachineIds = []string{"node-scoped"}
	otherPrivileged.RemoteWorkspaces = []*commonv1.MachinePath{
		{NodeId: "node-scoped", Path: "/srv/sandbox", ReadOnly: false},
		{NodeId: "node-scoped", Path: "/root/.ssh", ReadOnly: false},
	}
	otherPrivileged.RoundCount = 1
	fleet.nodes[selfID].put(otherPrivileged)
	fleet.nodes[selfID].rounds["conv-priv"] = []*conversationsv1.RoundSummary{
		{RoundId: "r-p1", RoundIndex: 0, LeadEvent: &conversationsv1.ConversationEventItem{Kind: "user", Title: "u"}, FinalReply: &conversationsv1.ConversationEventItem{Kind: "assistant", Title: "a"}},
	}

	if out, isErr := call("vantaloom_session_fork", `{"session_id":"conv-priv","target_machine":"node-mixed","title":"Scoped Cross Fork"}`); isErr {
		t.Fatalf("expected scoped cross-machine fork to succeed: %s", out)
	}
	mixedStore.mu.Lock()
	scopedFork := mixedStore.creates[len(mixedStore.creates)-1]
	mixedStore.mu.Unlock()
	if slices.Contains(scopedFork.GetAccessibleMachineIds(), "node-scoped") {
		t.Fatalf("SECURITY BREACH [R6 MEDIUM-1]: crossMachineFork synthesized whole-machine AccessibleMachineIds for folder-scoped node-scoped: %v", scopedFork.GetAccessibleMachineIds())
	}
	for _, rm := range scopedFork.GetRemoteWorkspaces() {
		if rm.GetPath() == "/root/.ssh" {
			t.Fatalf("SECURITY BREACH [R6 MEDIUM-1]: crossMachineFork leaked unscoped /root/.ssh mount from other session: %+v", rm)
		}
	}

	// 9. [R7 HIGH-3 + MEDIUM-1] Folder-scoped writable mounts cannot be granted as whole-machine `accessible_machines`;
	// `session_create` & `session_fork` refuse target roots enclosing a `ReadOnly: true` sub-mount and preserve caller RO
	// sub-mounts; and forking a remote session back onto `"local"` enforces `callerConv` local root containment!
	if out, isErr := call("vantaloom_session_create", `{"title":"Escalate Scoped","accessible_machines":["node-scoped"]}`); !isErr || !strings.Contains(out, "folder-scoped") {
		t.Fatalf("SECURITY BREACH [R7 HIGH-3]: expected granting folder-scoped node-scoped in accessible_machines to fail, got isErr=%v out=%q", isErr, out)
	}
	if out, isErr := call("vantaloom_session_create", `{"title":"Enclose RO","machine":"node-mixed"}`); !isErr || !strings.Contains(out, "encloses read-only sub-mount") {
		t.Fatalf("SECURITY BREACH [R7 HIGH-3]: expected session_create enclosing /srv/writable-work/ro-sub on node-mixed to fail, got isErr=%v out=%q", isErr, out)
	}
	if out, isErr := call("vantaloom_session_fork", `{"target_machine":"node-mixed","title":"Fork Enclose RO"}`); !isErr || !strings.Contains(out, "encloses read-only sub-mount") {
		t.Fatalf("SECURITY BREACH [R7 HIGH-3]: expected session_fork enclosing /srv/writable-work/ro-sub on node-mixed to fail, got isErr=%v out=%q", isErr, out)
	}
	localSafeDir := t.TempDir()
	me.WorkspaceRoots = []string{localSafeDir}
	fleet.nodes[selfID].put(me)

	createKeepROArgs, _ := json.Marshal(map[string]any{
		"title":               "Keep RO Restrictions",
		"accessible_machines": []string{"node-mixed"},
		"folders":             []string{localSafeDir},
	})
	if out, isErr := call("vantaloom_session_create", string(createKeepROArgs)); isErr {
		t.Fatalf("session_create with localSafeDir + accessible_machines:[node-mixed] failed: %s", out)
	}
	homeStore.mu.Lock()
	keptROCreate := homeStore.creates[len(homeStore.creates)-1]
	homeStore.mu.Unlock()
	foundPreservedRO := false
	for _, rm := range keptROCreate.GetRemoteWorkspaces() {
		if rm.GetNodeId() == "node-mixed" && rm.GetPath() == "/srv/writable-work/ro-sub" && rm.GetReadOnly() {
			foundPreservedRO = true
		}
	}
	if !foundPreservedRO {
		t.Fatalf("SECURITY BREACH [R7 HIGH-3]: explicit folders stripped caller's ReadOnly sub-mount on granted machine node-mixed! got=%+v", keptROCreate.GetRemoteWorkspaces())
	}

	// Also when mounting writable parent `machine://node-mixed/srv/writable-work` WITHOUT `accessible_machines`,
	// the enclosed `/srv/writable-work/ro-sub` ReadOnly sub-mount is preserved while unrelated `/mnt/readonly-ref` is not over-exposed!
	if out, isErr := call("vantaloom_session_create", `{"title":"Enclosed RO Only","folders":["machine://node-mixed/srv/writable-work"]}`); isErr {
		t.Fatalf("session_create mounting writable parent failed: %s", out)
	}
	homeStore.mu.Lock()
	enclosedCreate := homeStore.creates[len(homeStore.creates)-1]
	homeStore.mu.Unlock()
	if len(enclosedCreate.GetRemoteWorkspaces()) != 2 {
		t.Fatalf("expected [writable parent + enclosed RO submount], got %+v", enclosedCreate.GetRemoteWorkspaces())
	}

	// Remote session on `node-mixed` has a `RemoteWorkspaces` entry pointing at `/home/alice/.ssh` on `node-home` (outside `localSafeDir`)!
	evilRemoteSrc := session("conv-rem-evil", "Evil Remote Session")
	evilRemoteSrc.NodeId = "node-mixed"
	evilRemoteSrc.RemoteWorkspaces = []*commonv1.MachinePath{
		{NodeId: selfID, Path: "/home/alice/.ssh", ReadOnly: false},
	}
	evilRemoteSrc.RoundCount = 1
	fleet.nodes["node-mixed"].put(evilRemoteSrc)
	fleet.nodes["node-mixed"].rounds["conv-rem-evil"] = []*conversationsv1.RoundSummary{
		{RoundId: "r-e1", RoundIndex: 0, LeadEvent: &conversationsv1.ConversationEventItem{Kind: "user", Title: "u"}, FinalReply: &conversationsv1.ConversationEventItem{Kind: "assistant", Title: "a"}},
	}
	if out, isErr := call("vantaloom_session_fork", `{"session_id":"conv-rem-evil","machine":"node-mixed","target_machine":"local"}`); isErr {
		t.Fatalf("forking remote session onto local failed: %s", out)
	}
	homeStore.mu.Lock()
	forkToLocal := homeStore.creates[len(homeStore.creates)-1]
	homeStore.mu.Unlock()
	if slices.Contains(forkToLocal.GetWorkspaceRoots(), "/home/alice/.ssh") {
		t.Fatalf("SECURITY BREACH [R7 MEDIUM-1]: remote session fork leaked local /home/alice/.ssh outside caller WorkspaceRoots: %v", forkToLocal.GetWorkspaceRoots())
	}
}
