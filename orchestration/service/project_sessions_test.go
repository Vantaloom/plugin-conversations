package service

import (
	"strings"
	"testing"
)

// L58 equal footing: a project's sessions are listed, found and messaged like any other session.
func TestProjectSessionsAreListedLikeAnyOther(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-me", "我"))
	in := session("conv-p", "工程里的会话")
	in.ProjectId, in.ProjectTitle = "proj-1", "重构"
	f.store.put(in)

	text, _ := f.call(t, "conv-me", "vantaloom_session_list", "")
	if !strings.Contains(text, "2 sessions match") || !strings.Contains(text, `conv-p · "工程里的会话"`) || !strings.Contains(text, `in project "重构"`) {
		t.Fatalf("list:\n%s", text)
	}
	text, _ = f.call(t, "conv-me", "vantaloom_session_list", `{"query":"工程里"}`)
	if !strings.Contains(text, "conv-p") {
		t.Fatalf("query:\n%s", text)
	}
	if text, isErr := f.call(t, "conv-me", "vantaloom_session_send", `{"session_id":"conv-p","message":"你好"}`); isErr {
		t.Fatalf("send to a project session: %s", text)
	}
}
