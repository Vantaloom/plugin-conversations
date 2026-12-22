package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	harness "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/contextguardian"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/transport"
)

func TestContextWindowClearedOnlyOnExplicitUnknown(t *testing.T) {
	s := &managedACPSession{host: &Handler{}, conversationID: "c1"}
	s.recordMeasuredContextUsage(356_000, 128_000, nil)
	s.recordMeasuredContextUsage(356_000, 0, nil)
	if s.lastContextWindow != 128_000 {
		t.Fatal("usage without a window erased a reported size")
	}
	s.recordMeasuredContextUsage(356_000, 0, map[string]any{"contextWindowUnknown": true})
	if s.lastContextWindow != 0 || s.lastContextUsed != 356_000 {
		t.Fatal("clearing the window must preserve the measured usage")
	}
}

func TestEvaluateContextGuardianStoresOneShotReminder(t *testing.T) {
	hit := make(chan contextguardian.UsageFact, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != contextguardian.EvaluatePath {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if got := r.Header.Get(transport.CapabilityHeader); got != contextguardian.Capability {
			t.Errorf("capability header=%q", got)
		}
		var fact contextguardian.UsageFact
		if err := json.NewDecoder(r.Body).Decode(&fact); err != nil {
			t.Errorf("decode fact: %v", err)
		}
		hit <- fact
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"reminderText":"<vantaloom_context_guardian>提醒</vantaloom_context_guardian>"}`))
	}))
	defer srv.Close()

	h := &Handler{env: plugin.RuntimeEnv{KernelURL: srv.URL, BaseClient: srv.Client()}}
	s := &managedACPSession{host: h, conversationID: "c1", runtimeID: "vantaloom", baseRuntimeID: "vantaloom", acceptsContextGuardian: true}
	h.evaluateContextGuardian(s, 160_000, 200_000, "usage")

	select {
	case fact := <-hit:
		if fact.ConversationID != "c1" || fact.UsedTokens != 160_000 || fact.WindowTokens != 200_000 || fact.Phase != "usage" {
			t.Fatalf("bad fact: %+v", fact)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("guardian endpoint was not called")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := s.drainContextGuardianReminder(); got != "" {
			if got != "<vantaloom_context_guardian>提醒</vantaloom_context_guardian>" {
				t.Fatalf("bad reminder %q", got)
			}
			if again := s.drainContextGuardianReminder(); again != "" {
				t.Fatalf("reminder was not one-shot: %q", again)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("reminder was not stored")
}

func TestCompactToolMountScope(t *testing.T) {
	tool := &harness.CapabilityToolDescriptor{Name: "vantaloom_compact_context", CrossAgent: true}
	for _, accepts := range []bool{true, false} {
		scope := mountScope{contextGuardian: accepts, crossAgentOnly: true}
		if scope.offers(tool) != accepts {
			t.Errorf("accepts_context_guardian %v: wrong tool scope", accepts)
		}
		scope.official = true
		if scope.offers(tool) {
			t.Error("the official track exposed the tool")
		}
	}
}

type unavailableGuardian struct {
	stubTurnCtxProvider
	message string
}

func (g *unavailableGuardian) ProvideTurnContext(context.Context, *connect.Request[acphostv1.ProvideTurnContextRequest]) (*connect.Response[acphostv1.ProvideTurnContextResponse], error) {
	return nil, connect.NewError(connect.CodeUnavailable, errors.New(g.message))
}

func TestGuardianRemovalClearsPendingReminder(t *testing.T) {
	provider := &unavailableGuardian{message: "capability provider unavailable"}
	host := &Handler{turnContexts: []turnContextSource{{key: "context-guardian", client: provider}}}
	session := &managedACPSession{host: host, runtimeID: "pi", acceptsContextGuardian: true, conversationID: "guardian-test"}
	session.addContextGuardianReminder("stale")
	if text, err := session.turnContextText(t.Context(), "next"); err != nil || text != "" {
		t.Fatalf("absent provider: %q, %v", text, err)
	}
	provider.message = "read failure"
	if text, err := session.turnContextText(t.Context(), "next"); err != nil || !strings.Contains(text, "read failure") {
		t.Fatalf("broken provider: %q, %v", text, err)
	}
	host.turnContexts[0].client = &stubTurnCtxProvider{}
	if text, err := session.turnContextText(t.Context(), "next"); err != nil || text != "" {
		t.Fatalf("reinstalled provider: %q, %v", text, err)
	}
	session.addContextGuardianReminder("fresh")
	if text, err := session.turnContextText(t.Context(), "next"); err != nil || !strings.Contains(text, "fresh") {
		t.Fatalf("live provider: %q, %v", text, err)
	}
}
