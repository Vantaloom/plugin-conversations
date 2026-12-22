package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	skillsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_skills/v1"
)

// Official subscription and Vantaloom's skills (G6, user decision 2026-12-11): the agent gets the conversation's skill
// list the way a user adds skills to it themselves — as skill folders it loads natively (the adapter decides how:
// Claude Code --plugin-dir, Codex skills/extraRoots/set…), never as text in its prompt. The folders are read when the
// agent starts; a skill added, removed, switched off or edited (SKILL.md touched) restarts it before its next turn.

// officialSkillFolders lists the conversation's effective skills (session skills hide same-named system skills;
// switched-off and unreadable ones are left out) and a key that changes when any of them does.
func (h *Handler) officialSkillFolders(ctx context.Context, convID string, excludeSource ...string) ([]*acphostv1.SkillFolder, string, error) {
	if h.agentSkills == nil || !inboxEligible(convID) {
		return nil, "", nil
	}
	excl := ""
	if len(excludeSource) > 0 {
		excl = strings.TrimSpace(excludeSource[0])
	}
	lCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := h.agentSkills.ListSkills(lCtx, connect.NewRequest(&skillsv1.ListSkillsRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		ExcludeSource:  excl,
	}))
	if err != nil {
		if providerAbsent(err) {
			return nil, "", nil // the skills plugin is switched off: no skills
		}
		return nil, "", fmt.Errorf("agent.skills: %w", err)
	}
	usable := func(sk *skillsv1.Skill) bool {
		return sk.GetEnabled() && sk.GetError() == "" && !sk.GetShadowed() && strings.TrimSpace(sk.GetDir()) != ""
	}
	seen := map[string]bool{}
	var out []*acphostv1.SkillFolder
	for _, list := range [][]*skillsv1.Skill{res.Msg.GetSession(), res.Msg.GetSystem()} {
		for _, sk := range list {
			if usable(sk) && !seen[sk.GetName()] {
				seen[sk.GetName()] = true
				out = append(out, &acphostv1.SkillFolder{Name: sk.GetName(), Dir: sk.GetDir()})
			}
		}
	}
	slices.SortFunc(out, func(a, b *acphostv1.SkillFolder) int { return strings.Compare(a.GetName(), b.GetName()) })
	var key []string
	for _, f := range out {
		mod := ""
		if st, err := os.Stat(filepath.Join(f.GetDir(), "SKILL.md")); err == nil {
			mod = st.ModTime().UTC().Format(time.RFC3339Nano)
		}
		key = append(key, f.GetName()+"="+f.GetDir()+"@"+mod)
	}
	return out, strings.Join(key, ";"), nil
}
