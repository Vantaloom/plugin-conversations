package service

import (
	"strings"
	"testing"
	acphost "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

func TestTextOnlyAttachmentUsesConversationPath(t *testing.T) {
	s := managedACPSession{mountScope: mountScope{textOnly: true}, agentCaps: &acp.AgentCapabilities{PromptCapabilities: &acp.PromptCapabilities{Image: true}}}
	path := "/scratch/downloads/示例 图.png"
	text, blocks := s.promptAttachments([]*acphost.PromptAttachment{{Label: "pic_1", MimeType: "image/png", Path: path}})
	if len(blocks) != 0 || !strings.Contains(text, path) || !strings.Contains(text, "[pic_1]") || strings.Contains(text, "could not") {
		t.Fatal("text-only prompt must reference the original attachment without opening it")
	}
}
