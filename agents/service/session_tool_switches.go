package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

// The Vantaloom tools a user switched off for one conversation (会话数据 page) live in that conversation's own folder,
// capabilities/tool-switches.json (builtin.session-files), next to its session-level skills, memory and MCP servers:
// a fork copies the folder and so carries them, deleting the conversation removes them. Every tools/list asks, so the
// switches are cached per conversation (this plugin is their only writer).
//
// They used to be one host-wide file (acp/session-tool-prefs.json, keyed by conversation id — a fork did not carry
// them, a deleted conversation left its entry behind); an entry still there moves into the conversation's folder the
// first time that conversation is asked about.

const toolSwitchesFile = "tool-switches.json"

type toolSwitchesDoc struct {
	Disabled []string `json:"disabled"`
}

// persistedToolPrefs is the old host-wide file, read only to move its entries.
type persistedToolPrefs struct {
	DisabledByConversation map[string][]string `json:"disabledByConversation"`
}

type cachedToolSwitches struct {
	path     string
	disabled map[string]bool
}

// disabledTools is the set of tools switched off for the conversation.
func (h *Handler) disabledTools(ctx context.Context, convID string) (map[string]bool, error) {
	c, err := h.toolSwitchesOf(ctx, convID)
	if err != nil || c == nil {
		return map[string]bool{}, err
	}
	return maps.Clone(c.disabled), nil
}

// setToolDisabled switches one tool off (or back on) for the conversation; reports whether anything changed.
func (h *Handler) setToolDisabled(ctx context.Context, convID, name string, disabled bool) (bool, error) {
	c, err := h.toolSwitchesOf(ctx, convID)
	if err != nil {
		return false, err
	}
	if c == nil || c.disabled[name] == disabled {
		return false, nil
	}
	next := maps.Clone(c.disabled)
	if disabled {
		next[name] = true
	} else {
		delete(next, name)
	}
	if err := writeToolSwitches(c.path, next); err != nil {
		return false, err
	}
	h.toolSwitchMu.Lock()
	h.toolSwitches[convID] = &cachedToolSwitches{path: c.path, disabled: next}
	h.toolSwitchMu.Unlock()
	return true, nil
}

// toolSwitchesOf loads (once) the conversation's switches; nil for a conversation that has none (model probes).
func (h *Handler) toolSwitchesOf(ctx context.Context, convID string) (*cachedToolSwitches, error) {
	if !inboxEligible(convID) {
		return nil, nil
	}
	h.toolSwitchMu.Lock()
	c := h.toolSwitches[convID]
	h.toolSwitchMu.Unlock()
	if c != nil {
		return c, nil
	}
	if h.sessionFiles == nil {
		return nil, errors.New("session files service unavailable: the tools switched off for this conversation cannot be read")
	}
	rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	res, err := h.sessionFiles.ResolveSession(rCtx, connect.NewRequest(&sessionfilesv1.ResolveSessionRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
	}))
	cancel()
	if err != nil {
		return nil, fmt.Errorf("resolve conversation folder: %w", err)
	}
	dir := strings.TrimSpace(res.Msg.GetPaths().GetCapabilities())
	if dir == "" {
		return nil, errors.New("session files returned no capabilities folder")
	}
	path := filepath.Join(dir, toolSwitchesFile)
	disabled, err := readToolSwitches(path)
	if err != nil {
		return nil, err
	}
	if disabled == nil {
		if disabled, err = h.moveLegacyToolSwitches(convID, path); err != nil {
			return nil, err
		}
	}
	c = &cachedToolSwitches{path: path, disabled: disabled}
	h.toolSwitchMu.Lock()
	if have := h.toolSwitches[convID]; have != nil {
		c = have
	} else {
		h.toolSwitches[convID] = c
	}
	h.toolSwitchMu.Unlock()
	return c, nil
}

// readToolSwitches reads the file; nil when there is none yet.
func readToolSwitches(path string) (map[string]bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc toolSwitchesDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := map[string]bool{}
	for _, n := range doc.Disabled {
		out[n] = true
	}
	return out, nil
}

func writeToolSwitches(path string, disabled map[string]bool) error {
	raw, err := json.MarshalIndent(toolSwitchesDoc{Disabled: slices.Sorted(maps.Keys(disabled))}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// moveLegacyToolSwitches moves the conversation's entry of the old host-wide file into its folder.
func (h *Handler) moveLegacyToolSwitches(convID, path string) (map[string]bool, error) {
	out := map[string]bool{}
	if h.toolPrefsStore == nil {
		return out, nil
	}
	cur, _ := h.toolPrefsStore.Get()
	legacy := cur.DisabledByConversation[convID]
	if len(legacy) == 0 {
		return out, nil
	}
	for _, n := range legacy {
		out[n] = true
	}
	if err := writeToolSwitches(path, out); err != nil {
		return nil, err
	}
	_, _, err := h.toolPrefsStore.Update(0, func(cur persistedToolPrefs) (persistedToolPrefs, error) {
		next := maps.Clone(cur.DisabledByConversation)
		delete(next, convID)
		return persistedToolPrefs{DisabledByConversation: next}, nil
	})
	return out, err
}
