package store

import (
	"testing"
	conv "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func TestTakenMailDeduplicatedAfterReopen(t *testing.T) {
	opts := Options{RootDir: t.TempDir()}
	eng, err := OpenEngine(opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.CreateConversation(&conv.CreateConversationRequest{ConversationId: "parent", Title: "parent"}); err != nil {
		t.Fatal(err)
	}
	item := &conv.QueuedPromptItem{Id: "mail-child-1", Kind: QueuedKindNotice, Content: "finished", Source: "subagent-report"}
	added, _, _, err := eng.AppendQueuedPrompt("parent", item)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err = eng.TakeQueuedPrompts("parent", []string{added.Id}, nil, false, ""); err != nil {
		t.Fatal(err)
	}
	if err = eng.Close(); err != nil {
		t.Fatal(err)
	}
	eng, err = OpenEngine(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	again, _, queue, err := eng.AppendQueuedPrompt("parent", item)
	if err != nil || len(queue) != 0 || again.Id != added.Id {
		t.Fatal("duplicate delivery after restart", err)
	}
}
