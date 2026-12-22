package store

import (
	"testing"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// L68: an artifact records the round that delivered it and where it was read from; delivering the same name again
// (no artifact id) is a new version of the same artifact, which moves to the round of that delivery; the ledger
// survives a reopen.
func TestPutArtifactRoundVersionAndSourceSurviveReopen(t *testing.T) {
	root := t.TempDir()
	eng, err := OpenEngine(Options{RootDir: root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "c1", Title: "t"}); err != nil {
		t.Fatal(err)
	}

	first, err := eng.PutArtifact(&conversationsv1.PutArtifactRequest{
		ConversationId: "c1", Name: "report.html", Kind: "html", MimeType: "text/html",
		Data: []byte("<h1>v1</h1>"), RoundId: "u-1", SourcePath: "D:/work/report.html",
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.GetVersion() != 1 || first.GetRoundId() != "u-1" || first.GetSourcePath() != "D:/work/report.html" {
		t.Fatalf("first delivery: %+v", first)
	}

	other, err := eng.PutArtifact(&conversationsv1.PutArtifactRequest{
		ConversationId: "c1", Name: "chart.svg", Kind: "image", MimeType: "image/svg+xml",
		Data:            []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 300 150"></svg>`),
		RoundId:         "u-1",
		ImageDimensions: &commonv1.ImageDimensions{Width: 300, Height: 150, Format: "svg"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if other.GetId() == first.GetId() {
		t.Fatal("a different name must be a different artifact")
	}
	if d := other.GetImageDimensions(); d.GetWidth() != 300 || d.GetHeight() != 150 {
		t.Fatalf("caller-measured dimensions not kept: %+v", d)
	}

	second, err := eng.PutArtifact(&conversationsv1.PutArtifactRequest{
		ConversationId: "c1", Name: "report.html", Kind: "html", MimeType: "text/html",
		Data: []byte("<h1>v2</h1>"), RoundId: "u-3", SourcePath: "D:/work/report.html",
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.GetId() != first.GetId() || second.GetVersion() != 2 || second.GetRoundId() != "u-3" {
		t.Fatalf("same name again must be version 2 of the same artifact in the new round: %+v", second)
	}
	got, err := eng.GetArtifact("c1", first.GetId(), true)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetText() != "<h1>v2</h1>" {
		t.Fatalf("the latest version is served, got %q", got.GetText())
	}
	if err := eng.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenEngine(Options{RootDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	items, _ := reopened.ListArtifacts("c1", "", nil)
	if len(items) != 2 {
		t.Fatalf("want 2 artifacts after reopen, got %d", len(items))
	}
	for _, a := range items {
		if a.GetId() != first.GetId() {
			continue
		}
		if a.GetVersion() != 2 || a.GetRoundId() != "u-3" || a.GetSourcePath() != "D:/work/report.html" {
			t.Fatalf("ledger fields lost on reopen: %+v", a)
		}
	}
}

// Bytes that are not UTF-8 never come back as text, even when the mime type looks textual (OOXML's
// "application/vnd.openxmlformats-…" contains "xml").
func TestGetArtifactServesBinaryAsData(t *testing.T) {
	eng, err := OpenEngine(Options{RootDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "c1"}); err != nil {
		t.Fatal(err)
	}
	blob := []byte{0x50, 0x4b, 0x03, 0x04, 0xff, 0xfe, 0x00, 0x81}
	put, err := eng.PutArtifact(&conversationsv1.PutArtifactRequest{
		ConversationId: "c1", Name: "deck.docx", Kind: "file",
		MimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", Data: blob, RoundId: "u-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := eng.GetArtifact("c1", put.GetId(), true)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetText() != "" || string(got.GetData()) != string(blob) {
		t.Fatalf("binary artifact must come back as data: text=%q data=%v", got.GetText(), got.GetData())
	}
}
