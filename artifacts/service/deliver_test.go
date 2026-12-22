package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

type fakeLedger struct {
	mu   sync.Mutex
	puts []*conversationsv1.PutArtifactRequest
}

func (f *fakeLedger) PutArtifact(_ context.Context, req *connect.Request[conversationsv1.PutArtifactRequest]) (*connect.Response[conversationsv1.PutArtifactResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts = append(f.puts, req.Msg)
	return connect.NewResponse(&conversationsv1.PutArtifactResponse{Artifact: &conversationsv1.ConversationArtifactItem{
		Id: "art_test", ConversationId: req.Msg.GetConversationId(), Name: req.Msg.GetName(), RoundId: req.Msg.GetRoundId(),
	}}), nil
}

func invoke(t *testing.T, c Capability, workspace, round string, args map[string]any) *harnessv1.InvokeCapabilityToolResponse {
	t.Helper()
	raw, _ := json.Marshal(args)
	res, err := c.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-1",
		RoundId:        round,
		ToolCallId:     "call-1",
		WorkspaceRoot:  workspace,
		ToolName:       deliverTool,
		ArgumentsJson:  string(raw),
	}))
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg
}

// The tool snapshots the file into the ledger with the round that delivered it and its absolute source path, and
// returns exactly the marker the agent copies into its reply.
func TestDeliverSnapshotsIntoLedgerAndReturnsMarker(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(ws, "out", "report.html")
	if err := os.WriteFile(src, []byte("<h1>hello</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	ledger := &fakeLedger{}
	res := invoke(t, Capability{Ledger: ledger}, ws, "u-7", map[string]any{"path": "out/report.html"})
	if res.GetIsError() {
		t.Fatalf("unexpected error: %s", res.GetContentText())
	}
	if res.GetContentText() != "[[artifact:file artifact://art_test|report.html]]" {
		t.Fatalf("the result must be exactly the marker, got %q", res.GetContentText())
	}
	if len(ledger.puts) != 1 {
		t.Fatalf("want one PutArtifact, got %d", len(ledger.puts))
	}
	put := ledger.puts[0]
	if put.GetConversationId() != "conv-1" || put.GetRoundId() != "u-7" || put.GetName() != "report.html" ||
		put.GetKind() != "html" || put.GetMimeType() != "text/html" || put.GetSourcePath() != src ||
		string(put.GetData()) != "<h1>hello</h1>" || put.GetArtifactId() != "" {
		t.Fatalf("ledger write: %+v", put)
	}

	// The snapshot is the bytes of that moment: editing the file afterwards does not reach the ledger.
	if err := os.WriteFile(src, []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if string(put.GetData()) != "<h1>hello</h1>" {
		t.Fatal("the delivered bytes changed with the file")
	}
}

func TestDeliverImagesAreImageMarkersAndSvgCarriesItsSize(t *testing.T) {
	ws := t.TempDir()
	svg := filepath.Join(ws, "chart.svg")
	if err := os.WriteFile(svg, []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 320"><rect/></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	ledger := &fakeLedger{}
	res := invoke(t, Capability{Ledger: ledger}, "", "u-1", map[string]any{"path": svg})
	if res.GetIsError() || !strings.HasPrefix(res.GetContentText(), "[[artifact:image artifact://") {
		t.Fatalf("svg delivery: %q", res.GetContentText())
	}
	put := ledger.puts[0]
	if put.GetKind() != "image" || put.GetMimeType() != "image/svg+xml" {
		t.Fatalf("svg class: %s %s", put.GetKind(), put.GetMimeType())
	}
	if d := put.GetImageDimensions(); d.GetWidth() != 640 || d.GetHeight() != 320 {
		t.Fatalf("svg size: %+v", d)
	}
}

func TestDeliverRefusals(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "empty.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	big, err := os.Create(filepath.Join(ws, "big.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(MaxArtifactBytes + 1); err != nil {
		t.Fatal(err)
	}
	big.Close()
	ledger := &fakeLedger{}
	c := Capability{Ledger: ledger}
	cases := []struct {
		name      string
		workspace string
		round     string
		path      string
		want      string
	}{
		{"missing file", ws, "u-1", "nope.md", "file not found"},
		{"folder", ws, "u-1", ".", "is a folder"},
		{"empty", ws, "u-1", "empty.txt", "is empty"},
		{"too big", ws, "u-1", "big.bin", "at most"},
		{"relative without workspace", "", "u-1", "a.md", "no workspace folder"},
		{"no round", ws, "", "empty.txt", "during a turn"},
		{"no path", ws, "u-1", "", "path is required"},
	}
	for _, tc := range cases {
		res := invoke(t, c, tc.workspace, tc.round, map[string]any{"path": tc.path})
		if !res.GetIsError() || !strings.Contains(res.GetContentText(), tc.want) {
			t.Errorf("%s: want error containing %q, got error=%v %q", tc.name, tc.want, res.GetIsError(), res.GetContentText())
		}
	}
	if len(ledger.puts) != 0 {
		t.Fatalf("refused deliveries must not reach the ledger: %d", len(ledger.puts))
	}
}

func TestMarkerLabelCannotBreakTheMarker(t *testing.T) {
	got := Marker("file", "art_1", "a|b[c]\nd.md")
	if got != "[[artifact:file artifact://art_1|abcd.md]]" {
		t.Fatalf("got %q", got)
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]string{
		"a.png": "image", "b.SVG": "image", "c.mp4": "video", "d.html": "html", "e.md": "report", "f.csv": "table",
		"g.go": "code", "h.json": "code", "i.txt": "text", "j.pdf": "file", "README": "text",
		"k.avi": "video", "l.mkv": "video", "m.wmv": "video", "n.ts": "code",
	}
	for name, kind := range cases {
		if got := classify(name, []byte("hello")).kind; got != kind {
			t.Errorf("%s: want %s, got %s", name, kind, got)
		}
	}
	// A text extension whose bytes are not UTF-8 is a plain file; an unknown binary is a plain file.
	if got := classify("x.md", []byte{0xff, 0xfe, 0x00}); got.kind != "file" || got.mime != "application/octet-stream" {
		t.Errorf("binary .md: %+v", got)
	}
	if got := classify("blob", []byte{0x00, 0x01}); got.kind != "file" {
		t.Errorf("unknown binary: %+v", got)
	}
}

func TestSvgSize(t *testing.T) {
	cases := []struct {
		src  string
		w, h uint32
		ok   bool
	}{
		{`<svg width="120" height="80"/>`, 120, 80, true},
		{`<svg width="120px" height="80.4px" viewBox="0 0 10 10"/>`, 120, 80, true},
		{`<svg width="100%" viewBox="0,0,300,150"/>`, 300, 150, true},
		{`<!-- c --><svg xmlns="http://www.w3.org/2000/svg"/>`, 0, 0, false},
		{`<html/>`, 0, 0, false},
	}
	for _, tc := range cases {
		w, h, ok := svgSize([]byte(tc.src))
		if ok != tc.ok || w != tc.w || h != tc.h {
			t.Errorf("%s: got %d×%d %v", tc.src, w, h, ok)
		}
	}
}

func TestDescribeIsCrossAgentAndTeachesTheMarker(t *testing.T) {
	res, err := Capability{}.DescribeCapabilities(context.Background(), connect.NewRequest(&harnessv1.DescribeCapabilitiesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	tools := res.Msg.GetTools()
	if len(tools) != 1 || tools[0].GetName() != deliverTool || !tools[0].GetCrossAgent() || !tools[0].GetAlwaysLoad() {
		t.Fatalf("descriptor: %+v", tools)
	}
	if !strings.Contains(tools[0].GetDescription(), "[[artifact:<type> artifact://<id>|<name>]]") {
		t.Fatal("the description must teach the marker")
	}
}

func TestDeliverResolvesAgentNativeDirsFileURLsAndPosixTempPaths(t *testing.T) {
	ws := t.TempDir()
	brainDir := filepath.Join(t.TempDir(), "brain", "agy-sess-9")
	codexImagesDir := filepath.Join(t.TempDir(), "codex-home", "generated_images")
	if err := os.MkdirAll(brainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(codexImagesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	planFile := filepath.Join(brainDir, "implementation_plan.md")
	if err := os.WriteFile(planFile, []byte("# Plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	imgFile := filepath.Join(codexImagesDir, "hero.png")
	if err := os.WriteFile(imgFile, []byte("\x89PNG\r\n\x1a\nfake"), 0o644); err != nil {
		t.Fatal(err)
	}

	ledger := &fakeLedger{}
	capSvc := Capability{Ledger: ledger}

	callWithDirs := func(pathArg string) *harnessv1.InvokeCapabilityToolResponse {
		raw, _ := json.Marshal(map[string]any{"path": pathArg})
		res, err := capSvc.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
			ConversationId: "conv-native",
			RoundId:        "r-1",
			ToolCallId:     "call-n",
			WorkspaceRoot:  ws,
			WorkspaceRoots: []string{ws},
			ReadableDirs:   []string{brainDir, codexImagesDir},
			ToolName:       deliverTool,
			ArgumentsJson:  string(raw),
		}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}

	// 1. Relative to Antigravity brain folder
	if r := callWithDirs("implementation_plan.md"); r.GetIsError() {
		t.Fatalf("relative brain file failed: %s", r.GetContentText())
	}
	if got := ledger.puts[len(ledger.puts)-1].GetSourcePath(); got != planFile {
		t.Fatalf("sourcePath=%q, want %q", got, planFile)
	}

	// 2. file:// URI with #L12 anchor
	slashPath := strings.ReplaceAll(planFile, `\`, "/")
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	if r := callWithDirs("file://" + slashPath + "#L12"); r.GetIsError() {
		t.Fatalf("file:// URI failed: %s", r.GetContentText())
	}

	// 3. $CODEX_HOME/generated_images/hero.png deduplicating leaf dir name
	if r := callWithDirs("$CODEX_HOME/generated_images/hero.png"); r.GetIsError() {
		t.Fatalf("$CODEX_HOME path failed: %s", r.GetContentText())
	}
	if got := ledger.puts[len(ledger.puts)-1].GetSourcePath(); got != imgFile {
		t.Fatalf("sourcePath=%q, want %q", got, imgFile)
	}

	// 4. Cross-platform candidate unit assertions (Windows `/tmp/...` & `/d/...` and POSIX)
	cands, _, err := deliverableCandidatesForOS(
		"/tmp/claude/report.txt",
		[]string{`D:\Work`},
		[]string{`C:\Users\Alice\AppData\Local\Temp\claude\proj\s1\scratchpad`},
		"windows",
		`C:\Users\Alice`,
		`C:\Users\Alice\AppData\Local\Temp`,
	)
	if err != nil || len(cands) == 0 || cands[0] != `C:\Users\Alice\AppData\Local\Temp\claude\report.txt` {
		t.Fatalf("windows /tmp normalisation failed: cands=%v err=%v", cands, err)
	}
	driveCands, _, err := deliverableCandidatesForOS(
		"/d/Projects/Vantaloom-ui/README.md",
		nil,
		nil,
		"windows",
		`C:\Users\Alice`,
		`C:\Users\Alice\AppData\Local\Temp`,
	)
	if err != nil || len(driveCands) != 1 || driveCands[0] != `D:\Projects\Vantaloom-ui\README.md` {
		t.Fatalf("windows /d/... normalisation failed: cands=%v err=%v", driveCands, err)
	}
}
