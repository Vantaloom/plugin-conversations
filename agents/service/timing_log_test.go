package service

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"vantaloom.dev/sdk/go/llmwire"
)

type slowFlushRecorder struct{ *httptest.ResponseRecorder }

func (w slowFlushRecorder) Flush() {
	time.Sleep(time.Second)
	w.ResponseRecorder.Flush()
}

func TestStreamTimingSeparatesClientFlushFromUpstreamRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const chunk = "data: {}\n\n"
		stream := &directStreamTiming{ReadCloser: io.NopCloser(strings.NewReader(chunk))}
		client := slowFlushRecorder{httptest.NewRecorder()}
		resp := &http.Response{
			Body: stream, StatusCode: http.StatusOK,
			Header: http.Header{"Content-Type": {"text/event-stream"}},
		}
		llmwire.RelayResponse(&timedRelayWriter{ResponseWriter: client, stream: stream}, resp, nil)
		if stream.readWait != 0 || stream.writeWait < time.Second || client.Body.String() != chunk {
			t.Fatalf("upstream read %v, client write %v, response %q", stream.readWait, stream.writeWait, client.Body)
		}
	})
}

func TestTimingLogRotatesAndDrains(t *testing.T) {
	path := filepath.Join(t.TempDir(), "timing.txt")
	old := bytes.Repeat([]byte("a"), timingLogLimit)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	timings := newTimingLog(path)
	timings.record("stage=first")
	timings.record("stage=second")
	timings.close()

	previous, err := os.ReadFile(path + ".1")
	if err != nil || !bytes.Equal(old, previous) {
		t.Fatalf("previous file: %v, size %d", err, len(previous))
	}
	current, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(current, []byte("stage=first\n")) ||
		!bytes.Contains(current, []byte("stage=second\n")) {
		t.Fatalf("current file: %v, %s", err, current)
	}
}

func TestTurnTimingCapturesReplyAndRunningState(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	const prompt = "fixture text must not appear in timing records"
	b.message("timing-round", prompt)
	b.turn("timing-round", prompt)
	b.h.timings.close()
	data, err := os.ReadFile(b.h.timings.path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(prompt)) || bytes.Contains(data, []byte("timing-round")) {
		t.Fatal("timings contain prompt text or the raw round ID")
	}
	stages := []string{
		"prompt_started", "prompt_returned", "reply_final_write", "final_flush_returned",
		"snapshot_finished", "mirrors_finished", "running_false", "finalize_returned",
	}
	for _, stage := range stages {
		_, after, found := bytes.Cut(data, []byte("stage="+stage+" "))
		if !found {
			t.Fatalf("missing or unordered stage %s: %s", stage, data)
		}
		data = after
	}
}
