package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	acp "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
)

// Keep timing data separate from mixed binary/diagnostic output. Only the
// current profile's ACP host writes this file. Never pass wire data or errors.
type timingLog struct {
	path    string
	mu      sync.Mutex
	lines   chan string
	done    chan struct{}
	dropped int
}

const timingLogLimit = 2 << 20

// Slow storage must not hold up a streamed reply or its settlement.
func newTimingLog(path string) *timingLog {
	lines := make(chan string, 512)
	l := &timingLog{path: path, lines: lines, done: make(chan struct{})}
	go func() {
		defer close(l.done)
		for line := range lines {
			if err := l.append(line); err != nil {
				log.Printf("[acp-host] could not save timing record: %s", line)
			}
		}
	}()
	return l
}

func (l *timingLog) record(format string, args ...any) {
	if l == nil {
		return
	}
	line := fmt.Sprintf("at_ms=%d ", time.Now().UnixMilli()) + fmt.Sprintf(format, args...)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lines == nil {
		return
	}
	if l.dropped > 0 {
		line += fmt.Sprintf(" dropped_before=%d", l.dropped)
	}
	select {
	case l.lines <- line + "\n":
		l.dropped = 0
	default:
		l.dropped++
	}
}

func (l *timingLog) close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.lines != nil {
		close(l.lines)
		l.lines = nil
		if l.dropped > 0 {
			log.Printf("[acp-host] %d timing records dropped during shutdown", l.dropped)
		}
	}
	l.mu.Unlock()
	<-l.done
}

func (l *timingLog) append(line string) error {
	info, err := os.Stat(l.path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if info != nil && info.Size()+int64(len(line)) > timingLogLimit {
		if err := os.Rename(l.path, l.path+".1"); err != nil {
			return err
		}
	}
	file, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(line); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func timingID(id string) string {
	if id == "" {
		return "-"
	}
	digest := sha256.Sum256([]byte(id))
	return hex.EncodeToString(digest[:8])
}

func (b *directBinding) logDirectTiming(request, stage string, start time.Time) {
	b.host.timings.record("conversation=%s request=%s stage=%s elapsed_ms=%d",
		timingID(b.conversation), timingID(request), stage, time.Since(start).Milliseconds())
}

func (s *managedACPSession) logTurnTiming(turn *turnState, stage string, start time.Time) {
	s.host.timings.record("conversation=%s turn=%d stage=%s elapsed_ms=%d",
		timingID(s.conversationID), turn.seq, stage, time.Since(start).Milliseconds())
}

// RelayResponse reads the upstream body and flushes those bytes downstream
// before reporting decoded SSE events. Measure Read separately so a slow
// downstream flush cannot be mistaken for waiting for upstream data.
type directStreamTiming struct {
	io.ReadCloser
	started, lastText, lastRead time.Time
	readWait, readAtText        time.Duration
	writeWait, writeAtText      time.Duration
	longestRead                 time.Duration
	bytesRead, bytesAtText      int64
	reads                       int
	returned                    bool
}

// Include the local HTTP flush in downstream time. The SDK uses
// http.ResponseController, which prefers FlushError over Flush.
type timedRelayWriter struct {
	http.ResponseWriter
	stream *directStreamTiming
}

func (w *timedRelayWriter) Write(p []byte) (int, error) {
	start := time.Now()
	n, err := w.ResponseWriter.Write(p)
	w.stream.writeWait += time.Since(start)
	return n, err
}

func (w *timedRelayWriter) FlushError() error {
	start := time.Now()
	err := http.NewResponseController(w.ResponseWriter).Flush()
	w.stream.writeWait += time.Since(start)
	return err
}

func (s *directStreamTiming) Read(p []byte) (int, error) {
	start := time.Now()
	n, err := s.ReadCloser.Read(p)
	s.lastRead = time.Now()
	wait := s.lastRead.Sub(start)
	s.readWait += wait
	s.longestRead = max(s.longestRead, wait)
	s.bytesRead += int64(n)
	if n > 0 {
		s.reads++
	}
	return n, err
}

func (s *directStreamTiming) log(b *directBinding, request, stage string, eventBytes int) {
	now := time.Now()
	gap, readGap, writeGap, afterRead := int64(-1), int64(-1), int64(-1), int64(-1)
	if !s.lastText.IsZero() {
		gap = now.Sub(s.lastText).Milliseconds()
		readGap = (s.readWait - s.readAtText).Milliseconds()
		writeGap = (s.writeWait - s.writeAtText).Milliseconds()
	}
	if !s.lastRead.IsZero() {
		afterRead = now.Sub(s.lastRead).Milliseconds()
	}
	bytesAfterText := int64(-1)
	if !s.lastText.IsZero() {
		bytesAfterText = s.bytesRead - s.bytesAtText
	}
	b.host.timings.record("conversation=%s request=%s stage=%s elapsed_ms=%d read_ms=%d write_ms=%d last_text_gap_ms=%d read_after_text_ms=%d write_after_text_ms=%d since_read_ms=%d body_bytes=%d reads=%d max_read_ms=%d bytes_after_text=%d event_bytes=%d",
		timingID(b.conversation), timingID(request), stage, now.Sub(s.started).Milliseconds(),
		s.readWait.Milliseconds(), s.writeWait.Milliseconds(), gap, readGap, writeGap, afterRead,
		s.bytesRead, s.reads, s.longestRead.Milliseconds(), bytesAfterText, eventBytes)
}

func (s *directStreamTiming) finish(b *directBinding, receipt *acp.DirectPolicyServiceSettleRequest) {
	stage := "stream_eof"
	if !s.returned {
		stage = "stream_aborted"
	} else if !receipt.Completed {
		stage = "stream_missing_completion"
	}
	s.log(b, receipt.RequestId, stage, 0)
}
