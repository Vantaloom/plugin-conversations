package service

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
)

// L42: installs blocked by Vantaloom's own sessions — wait for them to end (a pending install on disk, picked up by a
// poller, also after a restart) or stop them first. Vantaloom never stops a process it did not start.

const restartForInstall = "your agent's program is being updated"

// pendingInstallPollInterval: how often waiting installs look for an idle runtime (a variable for tests).
var pendingInstallPollInterval = 5 * time.Second

// runtimeInstalls is the host's install bookkeeping (zero value ready).
type runtimeInstalls struct {
	mu        sync.Mutex
	busy      map[string]bool   // base runtime -> a deploy is running
	lastError map[string]string // base runtime -> why the last waited-for install failed
	polling   bool
	resolved  map[string]cachedDownload // ResolveRuntimeDownload answers (runtime_download_resolve.go)
}

func (s *runtimeInstalls) begin(baseRtID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy == nil {
		s.busy = map[string]bool{}
	}
	if s.busy[baseRtID] {
		return false
	}
	s.busy[baseRtID] = true
	return true
}

func (s *runtimeInstalls) end(baseRtID string) {
	s.mu.Lock()
	delete(s.busy, baseRtID)
	s.mu.Unlock()
}

func (s *runtimeInstalls) isBusy(baseRtID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy[baseRtID]
}

func (s *runtimeInstalls) setLastError(baseRtID, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastError == nil {
		s.lastError = map[string]string{}
	}
	if msg == "" {
		delete(s.lastError, baseRtID)
	} else {
		s.lastError[baseRtID] = msg
	}
}

func (s *runtimeInstalls) lastErrorOf(baseRtID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastError[baseRtID]
}

// pendingInstall is a deploy waiting for the runtime's sessions to end (<acp-bins>/<runtime>.pending.json).
type pendingInstall struct {
	RuntimeID         string `json:"runtimeId"`
	Archive           string `json:"archive"`
	ArchiveFormat     string `json:"archiveFormat"`
	BinarySubpath     string `json:"binarySubpath"`
	Version           string `json:"version,omitempty"`
	Source            string `json:"source,omitempty"`
	RequestedAtUnixMs int64  `json:"requestedAtUnixMs"`
}

func (h *Handler) pendingInstallPath(baseRtID string) string {
	return h.runtimeBinDir(baseRtID) + ".pending.json"
}

func (h *Handler) hasPendingInstall(baseRtID string) bool {
	_, err := os.Stat(h.pendingInstallPath(baseRtID))
	return err == nil
}

func (h *Handler) writePendingInstall(baseRtID string, p pendingInstall) error {
	if err := os.MkdirAll(h.acpBinsDir(), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := h.pendingInstallPath(baseRtID) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, h.pendingInstallPath(baseRtID))
}

// pendingInstalls lists the waiting installs by base runtime.
func (h *Handler) pendingInstalls() map[string]pendingInstall {
	hits, _ := filepath.Glob(filepath.Join(h.acpBinsDir(), "*.pending.json"))
	out := map[string]pendingInstall{}
	for _, f := range hits {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var p pendingInstall
		if json.Unmarshal(raw, &p) != nil || strings.TrimSpace(p.Archive) == "" {
			log.Printf("acp-host: dropping an unreadable pending install %s", f)
			_ = os.Remove(f)
			continue
		}
		base := strings.TrimSuffix(filepath.Base(f), ".pending.json")
		out[base] = p
	}
	return out
}

// ensurePendingInstallPoller runs the waiting installs once their runtime is idle (every 5 s while any wait).
func (h *Handler) ensurePendingInstallPoller() {
	h.installs.mu.Lock()
	if h.installs.polling {
		h.installs.mu.Unlock()
		return
	}
	h.installs.polling = true
	h.installs.mu.Unlock()
	go func() {
		ticker := time.NewTicker(pendingInstallPollInterval)
		defer ticker.Stop()
		for {
			if h.runPendingInstallsOnce() == 0 {
				h.installs.mu.Lock()
				// a pending install written between the scan and here starts its own poller after this one stops
				h.installs.polling = false
				h.installs.mu.Unlock()
				if len(h.pendingInstalls()) > 0 {
					h.ensurePendingInstallPoller()
				}
				return
			}
			<-ticker.C
		}
	}()
}

// runPendingInstallsOnce deploys every waiting install whose runtime is idle; it returns how many still wait.
func (h *Handler) runPendingInstallsOnce() int {
	waiting := 0
	for base, p := range h.pendingInstalls() {
		if _, err := os.Stat(p.Archive); err != nil {
			h.installs.setLastError(base, "等待安装的下载包不见了："+p.Archive)
			_ = os.Remove(h.pendingInstallPath(base))
			continue
		}
		if len(h.sessionsUsingInstall(base)) > 0 || h.installs.isBusy(base) || h.activeAdapterClients()[base] == nil {
			waiting++
			continue
		}
		_ = os.Remove(h.pendingInstallPath(base))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		_, err := h.deployRuntime(ctx, deployRequest{
			runtimeID: p.RuntimeID, baseRtID: base, archive: p.Archive, archiveFormat: p.ArchiveFormat,
			binarySubpath: p.BinarySubpath, version: p.Version, source: p.Source,
		})
		cancel()
		if err != nil {
			log.Printf("acp-host: waited-for install of %s failed: %v", base, err)
			h.installs.setLastError(base, connectErrorMessage(err))
			continue
		}
		h.installs.setLastError(base, "")
	}
	return waiting
}

// stopSessionsUsingInstall closes the Vantaloom sessions running the install of baseRtID (their next turn starts the
// new program) and waits for their processes to exit.
func (h *Handler) stopSessionsUsingInstall(baseRtID string) int {
	sessions := h.sessionsUsingInstall(baseRtID)
	h.sessMu.Lock()
	for _, sess := range sessions {
		if cur := h.sessions[sess.conversationID]; cur == sess {
			delete(h.sessions, sess.conversationID)
		}
	}
	h.sessMu.Unlock()
	for _, sess := range sessions {
		h.closeForRestart(sess, restartForInstall)
	}
	deadline := time.After(10 * time.Second)
	for _, sess := range sessions {
		if sess.mp == nil {
			continue
		}
		select {
		case <-sess.mp.Done():
		case <-deadline:
			return len(sessions)
		}
	}
	return len(sessions)
}

// StopRuntimeSessions (L42) stops the Vantaloom sessions that use Vantaloom's install of the runtime.
func (h *Handler) StopRuntimeSessions(_ context.Context, req *connect.Request[acphostv1.StopRuntimeSessionsRequest]) (*connect.Response[acphostv1.StopRuntimeSessionsResponse], error) {
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	if rtID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("runtime_id is required"))
	}
	n := h.stopSessionsUsingInstall(h.resolveBaseRuntimeID(rtID))
	return connect.NewResponse(&acphostv1.StopRuntimeSessionsResponse{Stopped: int32(n)}), nil
}

// CancelRuntimeInstall (L42) drops a waiting install and its downloaded package.
func (h *Handler) CancelRuntimeInstall(_ context.Context, req *connect.Request[acphostv1.CancelRuntimeInstallRequest]) (*connect.Response[acphostv1.CancelRuntimeInstallResponse], error) {
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	if rtID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("runtime_id is required"))
	}
	base := h.resolveBaseRuntimeID(rtID)
	p, ok := h.pendingInstalls()[base]
	if !ok {
		return connect.NewResponse(&acphostv1.CancelRuntimeInstallResponse{}), nil
	}
	if err := os.Remove(h.pendingInstallPath(base)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := os.Remove(p.Archive); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("acp-host: remove the package of a cancelled install %s: %v", p.Archive, err)
	}
	return connect.NewResponse(&acphostv1.CancelRuntimeInstallResponse{Cancelled: true}), nil
}
