package store

import (
	"strings"
	"testing"
)

func TestToProtoEventSuppressesRedundantImportedAssistantDetail(t *testing.T) {
	inlineDup := ToProtoEvent(&DiskEventRecord{
		ID:     "imp-1",
		Kind:   "assistant",
		Title:  "你好！有什么要我做的吗？",
		Detail: "你好！有什么要我做的吗？",
	})
	if inlineDup.GetTitle() != "你好！有什么要我做的吗？" || inlineDup.GetDetail() != "" || inlineDup.GetDetailBlob() != nil {
		t.Fatalf("inline duplicate assistant detail must be suppressed: %+v", inlineDup)
	}

	longBody := strings.Repeat("长回复内容段落\n", 300) // > 4096 UTF-8 bytes
	preview := longBody[:210]
	blobDup := ToProtoEvent(&DiskEventRecord{
		ID:    "imp-2",
		Kind:  "assistant",
		Title: longBody,
		DetailBlob: &DiskBlobRef{
			BlobID:        "p0000:0:100:1000:12",
			ByteLength:    uint64(len(longBody)),
			InlinePreview: preview,
			Truncated:     true,
		},
	})
	if blobDup.GetTitle() != longBody || blobDup.GetDetail() != "" || blobDup.GetDetailBlob() != nil {
		t.Fatalf("blob-offloaded duplicate assistant detail must be suppressed: detail=%q blob=%+v", blobDup.GetDetail(), blobDup.GetDetailBlob())
	}

	distinct := ToProtoEvent(&DiskEventRecord{
		ID:     "live-1",
		Kind:   "assistant",
		Title:  "标题段",
		Detail: "不同的补充详情",
	})
	if distinct.GetDetail() != "不同的补充详情" {
		t.Fatalf("distinct assistant detail must never be swallowed: %+v", distinct)
	}
}
