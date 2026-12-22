package service

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vantaloom.dev/plugins/conversations/projects/sharedrepo"
	"vantaloom.dev/sdk/go/fsutil"
	"vantaloom.dev/sdk/go/node"
)

// The session roster (spec 7): SESSIONS.md at the top of every copy of the shared folder, written by Vantaloom only —
// git-ignored (never a commit, never a "change"), read-only on disk, refused by the tools. Rewritten in every copy at
// once whenever a session of the project is created, deleted, renamed, or its agent / folders / archive state change.

const sessionLinkPrefix = "vantaloom://sessions/"

func sessionDeepLink(sessionID, sessionNodeID, selfNodeID string) string {
	if node.IsLocal(sessionNodeID, selfNodeID) {
		return sessionLinkPrefix + sessionID
	}
	return fmt.Sprintf("vantaloom://machines/%s/sessions/%s", node.NormalizeID(sessionNodeID), sessionID)
}

// renderRoster is the roster's text: one row per top-level session, in the order they joined the project.
func renderRoster(title string, rows []*member, selfNodeID string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 会话名册 · %s\n\n", escapeCell(title))
	b.WriteString("> 由 Vantaloom 自动维护，只读：工程里的会话新建、删除、改名时自动更新。\n\n")
	if len(rows) == 0 {
		b.WriteString("还没有会话。\n")
		return b.String()
	}
	b.WriteString("| 会话 | 名称 | 智能体 | 连接 | 机器 | 工作文件夹 | 创建时间 | 状态 |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, m := range rows {
		agent := m.RuntimeName
		if agent == "" {
			agent = m.Runtime
		}
		if agent == "" {
			agent = "Vantaloom"
		}
		if m.Preset != "" {
			agent += " · " + m.Preset
		}
		folders := "—"
		if len(m.WorkspaceRoots) > 0 {
			quoted := make([]string, len(m.WorkspaceRoots))
			for i, r := range m.WorkspaceRoots {
				quoted[i] = "`" + strings.ReplaceAll(r, "`", "'") + "`"
			}
			folders = strings.Join(quoted, "<br>")
		}
		state := "—"
		if m.Archived {
			state = "已归档"
		}
		created := "—"
		if m.CreatedAtUnixMs > 0 {
			created = time.UnixMilli(m.CreatedAtUnixMs).Local().Format("2006-01-02 15:04")
		}
		link := sessionDeepLink(m.ID, m.NodeID, selfNodeID)
		fmt.Fprintf(&b, "| [`%s`](%s) | %s | %s | %s | %s | %s | %s | %s |\n",
			m.ID, link, escapeCell(m.Title), escapeCell(agent), trackLabel(m.TrackMode),
			machineLabel(m.NodeID, selfNodeID), folders, created, state)
	}
	return b.String()
}

func escapeCell(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "—"
	}
	return strings.ReplaceAll(s, "|", `\|`)
}

func trackLabel(mode string) string {
	switch mode {
	case "official":
		return "官方订阅"
	case "direct":
		return "专属直连"
	case "custom":
		return "模型网关"
	}
	return "—"
}

func machineLabel(nodeID, selfNodeID string) string {
	if node.IsLocal(nodeID, selfNodeID) {
		return "本机"
	}
	return escapeCell(nodeID)
}

// writeRoster puts the roster into one copy (only when its text changed); the file stays read-only.
func writeRoster(copyDir, text string) error {
	path := filepath.Join(copyDir, sharedrepo.RosterFile)
	if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, []byte(text)) {
		return nil
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Chmod(path, 0o644); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := fsutil.AtomicWriteFile(path, []byte(text), false); err != nil {
		return err
	}
	return os.Chmod(path, 0o444)
}
