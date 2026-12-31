package service

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

// Attachments of a user message (already in the conversation's downloads folder). Images go along as image content
// blocks when the agent declares it takes images in prompts; every attachment is also listed after the message
// with its label (the [pic_1] / [file_1] token in the text) and its path, so the agent can read the original.

const maxInlineImageBytes = 5 << 20

func formatBytes(n uint64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// promptAttachments returns the text to append after the user's message and the image blocks to send with it.
func (s *managedACPSession) promptAttachments(atts []*acphostv1.PromptAttachment) (string, []acp.ContentBlock) {
	if len(atts) == 0 {
		return "", nil
	}
	takesImages := s.agentCaps != nil && s.agentCaps.PromptCapabilities != nil && s.agentCaps.PromptCapabilities.Image
	var lines []string
	var images []acp.ContentBlock
	for _, a := range atts {
		label := ""
		if l := strings.TrimSpace(a.GetLabel()); l != "" {
			label = "[" + l + "] "
		}
		if s.mountScope.textOnly {
			lines = append(lines, fmt.Sprintf("- %s%q (%s) at %s", label, a.GetName(), a.GetMimeType(), a.GetPath()))
			continue
		}
		if strings.HasPrefix(a.GetMimeType(), "image/") {
			size := ""
			if a.GetWidth() > 0 {
				size = fmt.Sprintf(" (%d×%d)", a.GetWidth(), a.GetHeight())
			}
			if !takesImages {
				lines = append(lines, fmt.Sprintf("- %simage %q%s at %s — not sent inline (this agent takes no images in prompts); read the file to see it", label, a.GetName(), size, a.GetPath()))
				continue
			}
			data, err := os.ReadFile(a.GetPath())
			switch {
			case err != nil:
				lines = append(lines, fmt.Sprintf("- %simage %q could not be read (%v); tell the user it did not arrive", label, a.GetName(), err))
			case len(data) > maxInlineImageBytes:
				lines = append(lines, fmt.Sprintf("- %simage %q%s at %s — too large to attach inline (%s); read the file to see it", label, a.GetName(), size, a.GetPath(), formatBytes(uint64(len(data)))))
			default:
				images = append(images, acp.ContentBlock{Type: "image", MimeType: a.GetMimeType(), Data: base64.StdEncoding.EncodeToString(data)})
				lines = append(lines, fmt.Sprintf("- %simage %q%s — attached to this message; original file: %s", label, a.GetName(), size, a.GetPath()))
			}
			continue
		}
		lines = append(lines, fmt.Sprintf("- %s%q (%s) at %s — not inlined; read it with your file tools", label, a.GetName(), formatBytes(a.GetSize()), a.GetPath()))
	}
	return "\n\n<attachments>\nThe user attached these files (they are in this conversation's downloads folder):\n" + strings.Join(lines, "\n") + "\n</attachments>", images
}
