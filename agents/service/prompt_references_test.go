package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParsePromptRefs(t *testing.T) {
	refs := parsePromptRefs(`看看 @"C:\a b\x.go" 和 @src/y.ts 以及 @chat:"旧会话 · c-123" 还有 @git:"repo · main" 邮件 me@x.com @someone @src/y.ts`)
	if len(refs) != 3 {
		t.Fatalf("refs = %+v", refs)
	}
	if refs[0].value != `C:\a b\x.go` || refs[1].value != "src/y.ts" || !refs[2].chat || refs[2].value != "c-123" || refs[2].title != "旧会话" {
		t.Fatalf("refs = %+v", refs)
	}
}

func TestPathReferenceBlocks(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("alpha\r\nBETA\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := pathReferenceBlock("notes.txt", []string{root})
	if !strings.Contains(file, "Called the Read tool") || !strings.Contains(file, "     2\tBETA") {
		t.Fatalf("file block = %s", file)
	}
	dir := pathReferenceBlock(root, []string{root})
	if !strings.Contains(dir, "notes.txt") || !strings.Contains(dir, "sub/") {
		t.Fatalf("dir block = %s", dir)
	}
	outside := pathReferenceBlock(filepath.Join(t.TempDir(), "x.txt"), []string{root})
	if !strings.Contains(outside, "不在本会话可访问的文件夹里") {
		t.Fatalf("outside block = %s", outside)
	}
	if strings.Contains(pathReferenceBlock(`..\..\etc`, []string{root}), "Called the") {
		t.Fatal("escaped the root")
	}
}

func TestChatReferenceExportsTranscript(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	seedRounds(store, "c-old", [][]relayEv{
		{{"user", "旧任务", "", ""}, {"assistant", "旧答案", "done", ""}},
	})
	scratch := t.TempDir()
	out := h.promptReferences(context.Background(), "c-now", `参考 @chat:"旧会话 · c-old"`, []string{scratch}, scratch)
	file := filepath.Join(scratch, "references", "chat-c-old.md")
	if !strings.Contains(out, file) {
		t.Fatalf("block = %s", out)
	}
	// L55: the reference gives the agent the session id the vantaloom_session_* tools take, and its link.
	if !strings.Contains(out, "会话 id 是 c-old") || !strings.Contains(out, "vantaloom_session_*") || !strings.Contains(out, "vantaloom://sessions/c-old") {
		t.Fatalf("block lacks the session id for the session tools: %s", out)
	}
	data, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(data), "旧答案") {
		t.Fatalf("transcript = %s, %v", data, err)
	}
}
