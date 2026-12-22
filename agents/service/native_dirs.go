package service

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/sdk/go/acp"
)

// WorkspaceFilesAgentRoots is the narrow slice of `WorkspaceFilesServiceClient` `acp-host` uses to
// register per-conversation ACP agent native folders (L88).
type WorkspaceFilesAgentRoots interface {
	SetConversationAgentRoots(context.Context, *connect.Request[wfv1.SetConversationAgentRootsRequest]) (*connect.Response[wfv1.SetConversationAgentRootsResponse], error)
}

// nativeDirKey deduplicates native directory paths across Windows (case-insensitive) and POSIX.
func nativeDirKey(path string) string {
	clean := filepath.Clean(strings.TrimSpace(path))
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

// resolvedNativeDirs merges launch-plan `native_dirs` (resolving `{acp_session_id}`) with dynamic bridge updates.
func (s *managedACPSession) resolvedNativeDirs() []acp.NativeDirReport {
	s.mu.Lock()
	acpSID := s.acpSessionID
	launchSpecs := slices.Clone(s.launchNativeDirs)
	dynSpecs := slices.Clone(s.dynamicNativeDirs)
	s.mu.Unlock()

	var out []acp.NativeDirReport
	seen := map[string]int{}
	add := func(r acp.NativeDirReport) {
		if r.Path == "" {
			return
		}
		k := nativeDirKey(r.Path)
		if idx, ok := seen[k]; ok {
			out[idx] = r
			return
		}
		seen[k] = len(out)
		out = append(out, r)
	}
	for _, spec := range launchSpecs {
		if spec == nil {
			continue
		}
		resolved := acp.ResolveNativeDirPath(spec.GetPath(), acpSID)
		if resolved == "" {
			continue
		}
		label := strings.TrimSpace(spec.GetLabel())
		if label == "" {
			label = filepath.Base(resolved)
		}
		add(acp.NativeDirReport{
			Path:     resolved,
			Label:    label,
			ReadOnly: spec.GetReadOnly(),
		})
	}
	for _, d := range dynSpecs {
		if strings.TrimSpace(d.Path) == "" {
			continue
		}
		clean := filepath.Clean(strings.TrimSpace(d.Path))
		label := strings.TrimSpace(d.Label)
		if label == "" {
			label = filepath.Base(clean)
		}
		add(acp.NativeDirReport{
			Path:     clean,
			Label:    label,
			ReadOnly: d.ReadOnly,
		})
	}
	return out
}

func nativeDirsSyncSignature(dirs []acp.NativeDirReport) string {
	if len(dirs) == 0 {
		return ""
	}
	var b strings.Builder
	for i, d := range dirs {
		if i > 0 {
			b.WriteByte('\n')
		}
		st, err := os.Stat(d.Path)
		exists := err == nil && st.IsDir()
		fmt.Fprintf(&b, "%s|%s|ro=%t|exists=%t", nativeDirKey(d.Path), d.Label, d.ReadOnly, exists)
	}
	return b.String()
}

// syncNativeDirs records the session's native directories for capability tools (`ReadableDirs`) and registers
// them with `builtin.workspace-files` whenever the resolved specs or their on-disk existence change.
func (s *managedACPSession) syncNativeDirs(ctx context.Context) {
	if s == nil || !inboxEligible(s.conversationID) {
		return
	}
	dirs := s.resolvedNativeDirs()
	if len(dirs) == 0 {
		return
	}

	paths := make([]string, 0, len(dirs))
	protoSpecs := make([]*wfv1.AgentNativeRootSpec, 0, len(dirs))
	for _, d := range dirs {
		paths = append(paths, d.Path)
		protoSpecs = append(protoSpecs, &wfv1.AgentNativeRootSpec{
			Path:     d.Path,
			Label:    d.Label,
			ReadOnly: d.ReadOnly,
		})
	}
	s.setReadableDirs("native_dirs", paths)

	sig := nativeDirsSyncSignature(dirs)
	s.mu.Lock()
	if sig == s.lastNativeSyncKey {
		s.mu.Unlock()
		return
	}
	s.lastNativeSyncKey = sig
	s.mu.Unlock()

	if s.host == nil || s.host.workspaceFiles == nil {
		return
	}
	rCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := s.host.workspaceFiles.SetConversationAgentRoots(rCtx, connect.NewRequest(&wfv1.SetConversationAgentRootsRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: s.conversationID,
		Roots:          protoSpecs,
	}))
	if err != nil {
		log.Printf("[acp-host] %s: register agent native roots: %v", s.conversationID, err)
		// Reset signature so the next check retries registration.
		s.mu.Lock()
		if s.lastNativeSyncKey == sig {
			s.lastNativeSyncKey = ""
		}
		s.mu.Unlock()
	}
}

func (s *managedACPSession) recordDynamicNativeDirs(dirs []acp.NativeDirReport) {
	if len(dirs) == 0 {
		return
	}
	s.mu.Lock()
	s.dynamicNativeDirs = slices.Clone(dirs)
	s.mu.Unlock()
	s.syncNativeDirs(context.Background())
}

// checkLazyNativeDirs re-checks on-disk existence of declared native folders (such as Antigravity's `brain/<id>`
// or Codex's `generated_images`, which the agent creates lazily on its first artifact write).
func (s *managedACPSession) checkLazyNativeDirs() {
	s.syncNativeDirs(context.Background())
}
