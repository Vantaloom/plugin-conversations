package service

import (
	"context"
	"strings"
	"testing"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
)

// H9: the providers get the user's message; what they give for this turn alone comes every turn it is given, even
// when nothing fingerprinted changed; the skill marks go to the agent without their slash; an official-subscription
// conversation that names a Vantaloom skill is told how to use it instead.
func TestNamedSkillTextComesWithItsTurn(t *testing.T) {
	skills := &fakeTurnContext{}
	h := newCapabilityHandler(t, skills, nil, nil, nil)
	sess := &managedACPSession{host: h, conversationID: "c1", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY}
	ctx := context.Background()
	skills.set("s1", "<vantaloom_skills>A</vantaloom_skills>")
	if _, err := sess.turnContextText(ctx, "hello"); err != nil {
		t.Fatal(err)
	}

	skills.turn = `<vantaloom_skill name="review">steps</vantaloom_skill>`
	text, err := sess.turnContextText(ctx, "/skill:review 看看")
	if err != nil || !strings.Contains(text, `name="review"`) || strings.Contains(text, "<vantaloom_skills>") {
		t.Fatalf("named, list unchanged: %q %v", text, err)
	}
	if skills.lastPrompt != "/skill:review 看看" {
		t.Fatalf("the provider got %q", skills.lastPrompt)
	}
	if text, _ := sess.turnContextText(ctx, "/skill:review again"); !strings.Contains(text, `name="review"`) {
		t.Fatalf("named again: %q", text)
	}

	if got := skillMarksForAgent("/skill:review 看看，再用 /skill:deploy；a/skill:x 不算"); got != "skill:review 看看，再用 skill:deploy；a/skill:x 不算" {
		t.Fatalf("marks: %q", got)
	}

	official := &managedACPSession{host: h, conversationID: "c2", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION}
	if _, err := official.turnContextText(ctx, "/skill:review 看看"); err == nil || !strings.Contains(err.Error(), "官方订阅") {
		t.Fatalf("official: %v", err)
	}
	if text, err := official.turnContextText(ctx, "plain"); err != nil || text != "" {
		t.Fatalf("official plain: %q %v", text, err)
	}
}
