package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/sdk/go/node"
)

// Turn context: text other plugins hand every agent at the start of a user turn — the skill list
// (builtin.agent-skills), the memory (builtin.agent-memory). Each agent process remembers the fingerprint it was told
// per source; the text goes at the end of the user message only when that changed (a new process is told everything
// non-empty). Never mid-turn, never in official subscription
// (docs/research/v3-roadmap-2026-12/E4-unified-skills-mcp-memory.md S9–S12).

// turnContextSource is one provider ("agent.turn-context.<key>").
type turnContextSource struct {
	key    string
	client acp_hostv1connect.AgentTurnContextServiceClient
}

// turnContextKeys are the providers acp-host asks, in the order their text is appended. "project" (builtin.projects,
// L58) also brings the conversation's copy of its project's shared folder up to date before the agent starts working.
var turnContextKeys = []string{"rules", "skills", "memory", "project", "task-mode", "browser", "context-guardian"}

func isLiveRuntimeStateTurnContextKey(key string) bool {
	return key == "browser"
}

func turnContextCapability(key string) string { return "agent.turn-context." + key }

// providerAbsent: the kernel has no enabled plugin for the capability (the user turned it off) — not an error.
func providerAbsent(err error) bool {
	return connect.CodeOf(err) == connect.CodeUnavailable && strings.Contains(err.Error(), "capability provider unavailable")
}

// skipsMountedTools: model probes get no mounted tools; every real conversation does (official subscription
// included, scoped by mountScope.official).
func skipsMountedTools(convID string) bool {
	return strings.HasPrefix(convID, "_probe_models_")
}

// skipsCrossAgentCapabilities: model probes and official subscription get no turn context (skill list, memory —
// text added to the prompt; an official agent's prompt is never touched).
func skipsCrossAgentCapabilities(convID string, track acphostv1.AgentTrackMode) bool {
	return strings.HasPrefix(convID, "_probe_models_") || track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION
}

// turnContextText collects what changed since this agent process was last told and records the new fingerprints.
// A provider that errors fails the turn (S40); a provider that is switched off contributes nothing — an agent that
// was told something by it hears once that it no longer applies (S39).
func (s *managedACPSession) turnContextText(ctx context.Context, promptText string) (string, error) {
	if strings.HasPrefix(s.conversationID, "_probe_models_") {
		return "", nil
	}
	isOfficial := s.trackMode == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION
	if isOfficial && namedSkillMarkRe.MatchString(promptText) {
		return "", errors.New("官方订阅会话里 Vantaloom 的技能已作为智能体自己的技能挂上：请用智能体自己的技能命令（「/」菜单里的命令），不用 /skill:名字")
	}
	var turnTexts []string
	type change struct{ key, fp, text string }
	var changes []change
	// Built in: the sub-agent models a Vantaloom agent may name (E6 C1–C5).
	if !isOfficial {
		if text, ok, err := s.subagentModelsTurnContext(ctx); err != nil {
			return "", fmt.Errorf("sub-agent models: %w", err)
		} else if ok {
			fp := noticeFingerprint(text)
			s.mu.Lock()
			told := s.injectedContext[subagentModelsContextKey]
			s.mu.Unlock()
			if fp != told {
				changes = append(changes, change{key: subagentModelsContextKey, fp: fp, text: text})
			}
		}
	}
	// Built in: L96 fingerprinted <vantaloom_machines> block (zero tokens when len(remoteAccessibleMachines) == 0;
	// skipped on Official Subscription so official prompts are never touched).
	if !isOfficial {
		mText, mFP := s.machinesTurnContext(ctx)
		s.mu.Lock()
		told := s.injectedContext[machinesContextKey]
		s.mu.Unlock()
		if mFP != "" && mFP != told {
			changes = append(changes, change{key: machinesContextKey, fp: mFP, text: mText})
		} else if mFP == "" && told != "" {
			changes = append(changes, change{
				key:  machinesContextKey,
				fp:   "",
				text: "<vantaloom_machines>\nRemote machine access was removed from this session; only the local machine remains accessible.\n</vantaloom_machines>",
			})
		}
	}
	// Built in: folders added or removed since this agent process started (session_folders.go).
	if !isOfficial {
		if text := s.foldersNotice(); text != "" {
			s.mu.Lock()
			told := s.injectedContext[foldersContextKey]
			s.mu.Unlock()
			if fp := noticeFingerprint(text); fp != told {
				changes = append(changes, change{key: foldersContextKey, fp: fp, text: text})
			}
		}
	}
	for _, src := range s.host.turnContexts {
		if src.key == "context-guardian" && !s.usesContextGuardian() {
			continue
		}
		if src.client == nil || (isOfficial && !isLiveRuntimeStateTurnContextKey(src.key)) {
			continue
		}
		s.mu.Lock()
		told := s.injectedContext[src.key]
		s.mu.Unlock()
		res, err := src.client.ProvideTurnContext(ctx, connect.NewRequest(&acphostv1.ProvideTurnContextRequest{
			ConversationId: s.conversationID,
			RuntimeId:      s.runtimeID,
			PromptText:     promptText,
			BaseRuntimeId:  s.baseRuntimeID,
			ExcludeSource:  s.keepsOwnSkillsExcludeSource,
			TrackMode:      s.trackMode,
		}))
		// A usage notification may have arrived just before the plugin was
		// disabled. Deliver it only while its provider is still available.
		if src.key == "context-guardian" {
			reminder := s.drainContextGuardianReminder()
			if err != nil {
				if !providerAbsent(err) {
					turnTexts = append(turnTexts, "<vantaloom_context_guardian_error>上下文守护读取失败："+err.Error()+"</vantaloom_context_guardian_error>")
				}
				continue
			}
			if reminder != "" {
				turnTexts = append(turnTexts, reminder)
			}
		}
		if err != nil {
			if !providerAbsent(err) {
				return "", fmt.Errorf("%s: %w", turnContextCapability(src.key), err)
			}
			if told != "" {
				tag := "vantaloom_" + src.key
				changes = append(changes, change{key: src.key, text: "<" + tag + ">\nNo longer provided by Vantaloom; disregard what was given earlier.\n</" + tag + ">"})
			}
			continue
		}
		s.setReadableDirs(src.key, res.Msg.GetReadableDirs())
		if t := strings.TrimSpace(res.Msg.GetTurnText()); t != "" {
			turnTexts = append(turnTexts, t) // this turn only: never skipped by the fingerprint
		}
		fp := strings.TrimSpace(res.Msg.GetFingerprint())
		if fp == told {
			continue
		}
		changes = append(changes, change{key: src.key, fp: fp, text: strings.TrimSpace(res.Msg.GetText())})
	}
	if len(changes) == 0 {
		return turnOnly(turnTexts), nil
	}
	var b strings.Builder
	s.mu.Lock()
	if s.injectedContext == nil {
		s.injectedContext = map[string]string{}
	}
	for _, c := range changes {
		s.injectedContext[c.key] = c.fp
		if c.text == "" {
			continue
		}
		b.WriteString("\n\n")
		b.WriteString(c.text)
	}
	s.mu.Unlock()
	b.WriteString(turnOnly(turnTexts))
	return b.String(), nil
}

// turnOnly joins this turn's texts when nothing fingerprinted changed.
func turnOnly(texts []string) string {
	var b strings.Builder
	for _, t := range texts {
		b.WriteString("\n\n")
		b.WriteString(t)
	}
	return b.String()
}

// namedSkillMarkRe is the composer's skill mark (apps/workbench/shared/prompt-token-parse.ts SKILL_COMMAND_REGEX).
var namedSkillMarkRe = regexp.MustCompile(`(^|\s)/skill:([a-zA-Z0-9_-]+)`)

// skillMarksForAgent writes the user's `/skill:name` marks as `skill:name` in what goes to the agent: a message must
// not start with something the agent takes for one of its own slash commands (the skill's text comes with the turn
// context). The stored message keeps the marks.
func skillMarksForAgent(text string) string {
	return namedSkillMarkRe.ReplaceAllString(text, "${1}skill:${2}")
}

// clearInjectedTurnContext forgets the fingerprints told to this session so the very next turn after an in-process
// context compaction re-injects all active turn-context blocks (including L82 <vantaloom_task_mode>). What earlier
// prompts had told is gone with them (prompt_log.go).
func (s *managedACPSession) clearInjectedTurnContext() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.injectedContext)
	for i := range s.prompts {
		s.prompts[i].told = nil
	}
}

// setReadableDirs records the folders a turn-context provider points the agent at (its skills, its memory); file
// tools may read there (readableDirs, passed with every Vantaloom tool call).
func (s *managedACPSession) setReadableDirs(key string, dirs []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readableDirsBy == nil {
		s.readableDirsBy = map[string][]string{}
	}
	s.readableDirsBy[key] = slices.Clone(dirs)
}

// readableDirs contains provider folders and local read-only mounts.
func (s *managedACPSession) readableDirs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, mount := range s.remoteMounts {
		if mount.GetReadOnly() && node.IsLocal(mount.GetNodeId(), s.nodeID) && filepath.IsAbs(mount.GetPath()) {
			out = append(out, mount.GetPath())
		}
	}
	for _, key := range slices.Sorted(maps.Keys(s.readableDirsBy)) {
		for _, d := range s.readableDirsBy[key] {
			if d = strings.TrimSpace(d); d != "" && !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return out
}
