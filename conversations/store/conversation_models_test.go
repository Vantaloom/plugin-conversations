package store

import (
	"slices"
	"testing"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// E6: each conversation has its own available models and sub-agent settings; sub-agent models stay a subset of the
// available ones; an old conversation is "not initialized" until its list is first set.
func TestConversationOwnsItsModelsAndSubagentSettings(t *testing.T) {
	eng, err := OpenEngine(Options{RootDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	old, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "c-old", Title: "旧"})
	if err != nil {
		t.Fatal(err)
	}
	if old.GetAllowedModelsInitialized() {
		t.Fatal("a conversation created without a list is not initialized")
	}
	fresh, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{
		ConversationId: "c-new", Title: "新", AllowedModelsInitialized: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.GetAllowedModelsInitialized() || len(fresh.GetAllowedModelIds()) != 0 || fresh.GetSubagentInheritDisabled() {
		t.Fatalf("new gateway conversation: %+v", fresh)
	}

	got, err := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{
		ConversationId: "c-old", ReplaceAllowedModelIds: true, AllowedModelIds: []string{"ch1::a", "ch2::b"},
		ReplaceSubagentModelIds: true, SubagentModelIds: []string{"ch2::b", "ch9::not-allowed", "CH2::B"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.GetAllowedModelsInitialized() || !slices.Equal(got.GetSubagentModelIds(), []string{"ch2::b"}) {
		t.Fatalf("after first edit: init=%v subagent=%v", got.GetAllowedModelsInitialized(), got.GetSubagentModelIds())
	}
	off := true
	got, err = eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{
		ConversationId: "c-old", ReplaceAllowedModelIds: true, AllowedModelIds: []string{"ch1::a"}, SubagentInheritDisabled: &off,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.GetSubagentModelIds()) != 0 || !got.GetSubagentInheritDisabled() {
		t.Fatalf("removing a model from the list drops it as sub-agent model: %+v", got)
	}
	other, _, _, err := eng.GetConversation("c-new")
	if err != nil {
		t.Fatal(err)
	}
	if len(other.GetAllowedModelIds()) != 0 || other.GetSubagentInheritDisabled() {
		t.Fatalf("another conversation must not change: %+v", other)
	}
}

// E6 D: an agent's named sub-agent slots (Antigravity's Model tiers) each name one of the conversation's sub-agent
// models; a model that stops being a sub-agent model leaves its slot, and the slots survive a reopen and a fork.
func TestSubagentModelSlotsStayWithinTheSubagentModels(t *testing.T) {
	root := t.TempDir()
	eng, err := OpenEngine(Options{RootDir: root})
	if err != nil {
		t.Fatal(err)
	}
	created, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{
		ConversationId: "c-agy", Title: "agy", AllowedModelsInitialized: true,
		AllowedModelIds:    []string{"ch1::pro", "ch1::flash"},
		SubagentModelIds:   []string{"ch1::pro", "ch1::flash"},
		SubagentModelSlots: map[string]string{"pro": "ch1::pro", "flash": "ch1::flash", "flash_lite": "ch9::other"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := created.GetSubagentModelSlots(); len(got) != 2 || got["pro"] != "ch1::pro" || got["flash"] != "ch1::flash" {
		t.Fatalf("created slots: %v", got)
	}
	got, err := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{
		ConversationId: "c-agy", ReplaceSubagentModelIds: true, SubagentModelIds: []string{"ch1::pro"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if slots := got.GetSubagentModelSlots(); len(slots) != 1 || slots["pro"] != "ch1::pro" {
		t.Fatalf("a model no longer a sub-agent model leaves its slot: %v", slots)
	}
	got, err = eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{
		ConversationId: "c-agy", ReplaceSubagentModelSlots: true, SubagentModelSlots: map[string]string{"flash": "ch1::pro"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if slots := got.GetSubagentModelSlots(); len(slots) != 1 || slots["flash"] != "ch1::pro" {
		t.Fatalf("replaced slots: %v", slots)
	}
	eng.Close()

	eng, err = OpenEngine(Options{RootDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	again, _, _, err := eng.GetConversation("c-agy")
	if err != nil {
		t.Fatal(err)
	}
	if slots := again.GetSubagentModelSlots(); slots["flash"] != "ch1::pro" {
		t.Fatalf("slots after reopen: %v", slots)
	}
}

func TestCrossTrackForkToGatewayInitializesEmptyAllowedModels(t *testing.T) {
	eng, err := OpenEngine(Options{RootDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Official subscription conversation starts with AllowedModelsInitialized == false
	src, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{
		ConversationId:    "c-off",
		Title:             "Official Conv",
		Runtime:           "claude-code--off",
		TrackMode:         "official",
		ConnectionPoolKey: "official:claude-code--off",
		ActiveModelId:     "default",
	})
	if err != nil {
		t.Fatal(err)
	}
	if src.GetAllowedModelsInitialized() {
		t.Fatalf("expected official source AllowedModelsInitialized=false")
	}

	// Cross-track Fork to Gateway ("custom") without TargetAllowedModelIds MUST initialize AllowedModelsInitialized=true with empty AllowedModelIds!
	f := false
	forked, err := eng.ForkConversationWithRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId:    "c-off",
		TargetRuntime:           "vantaloom--gw",
		TargetRuntimeName:       "GW Agent",
		TargetTrackMode:         "custom",
		TargetConnectionPoolKey: "gateway",
		RetainContext:           &f,
		RetainAllowedModels:     &f,
	})
	if err != nil {
		t.Fatalf("ForkConversationWithRequest: %v", err)
	}
	if !forked.GetAllowedModelsInitialized() || len(forked.GetAllowedModelIds()) != 0 {
		t.Fatalf("expected cross-track fork to gateway to have AllowedModelsInitialized=true and AllowedModelIds=[], got init=%v ids=%v",
			forked.GetAllowedModelsInitialized(), forked.GetAllowedModelIds())
	}
	if forked.GetActiveModelId() != "" {
		t.Fatalf("expected cross-pool fork ActiveModelId='', got %q", forked.GetActiveModelId())
	}

	// Reverse cross-track Fork from Gateway (AllowedModelsInitialized=true) -> Official (without TargetAllowedModelIds) must NOT lock Official to 0 models!
	revForked, err := eng.ForkConversationWithRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId:    forked.GetId(),
		TargetRuntime:           "claude-code--off",
		TargetRuntimeName:       "Official Agent",
		TargetTrackMode:         "official",
		TargetConnectionPoolKey: "official:claude-code--off",
		RetainContext:           &f,
		RetainAllowedModels:     &f,
	})
	if err != nil {
		t.Fatalf("Reverse ForkConversationWithRequest: %v", err)
	}
	if revForked.GetAllowedModelsInitialized() {
		t.Fatalf("expected cross-track fork to official without targetAllowedModelIds to have AllowedModelsInitialized=false")
	}
}
