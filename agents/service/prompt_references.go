package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/filehistory"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/textclip"
)

// References in the user's message (ported from the legacy runtime's prompt_token_inject.go): the composer leaves
// tokens in the text — @"path" / @path for files and folders, @chat:"title · id" for another conversation. The
// message itself is stored and shown exactly as typed; what the agent gets has blocks appended, shaped like the
// results of a Read / ls tool call (the form agents are trained on):
//   - file    → its content with line numbers (at most 2000 lines / 200 KB; binary files only described);
//   - folder  → its entries (at most 1000);
//   - @chat   → the conversation's transcript exported to <scratchpad>/references/, the agent is told where.
// Paths outside the conversation's folders (scratchpad included) are not read. Limits: 8 paths, 3 conversations,
// 400 KB of blocks in total.

const (
	maxPromptPathRefs        = 8
	maxPromptChatRefs        = 3
	maxPromptFileLines       = 2000
	maxPromptFileBytes       = 200 * 1024
	maxPromptDirEntries      = 1000
	maxPromptTranscriptLines = 5000
	maxPromptInjectBytes     = 400 * 1024
)

var (
	promptQuotedAtPattern = regexp.MustCompile(`(^|\s)@"([^"]+)"`)
	promptBareAtPattern   = regexp.MustCompile(`(^|\s)@([^\s"]+)`)
)

type promptRef struct {
	chat   bool
	nodeID string // optional remote machine id (chat or machine:// path)
	value  string // path, or conversation id
	title  string // conversation title (chat)
}

// formatSessionDeepLink formats a session or round deep link, machine-qualifying remote sessions (L96).
func formatSessionDeepLink(nodeID, convID, roundID, selfID string) string {
	base := "vantaloom://sessions/" + strings.TrimSpace(convID)
	if strings.TrimSpace(nodeID) != "" && !node.IsLocal(nodeID, selfID) {
		base = "vantaloom://machines/" + node.NormalizeID(nodeID) + "/sessions/" + strings.TrimSpace(convID)
	}
	if r := strings.TrimSpace(roundID); r != "" {
		return base + "/rounds/" + r
	}
	return base
}

// parseSessionDeepLinkURI parses `vantaloom://sessions/<convId>[/rounds/<roundId>]` and
// `vantaloom://machines/<nodeId>/sessions/<convId>[/rounds/<roundId>]`.
func parseSessionDeepLinkURI(raw, selfID string) (nodeID, convID, roundID string, ok bool) {
	s := strings.TrimSpace(raw)
	switch {
	case strings.HasPrefix(s, "vantaloom://machines/"):
		rest := strings.TrimPrefix(s, "vantaloom://machines/")
		rawNode, after, has := strings.Cut(rest, "/sessions/")
		if !has || strings.TrimSpace(rawNode) == "" || strings.TrimSpace(after) == "" {
			return "", "", "", false
		}
		if dec, err := url.PathUnescape(rawNode); err == nil && dec != "" {
			rawNode = dec
		}
		cID, rID, hasR := strings.Cut(after, "/rounds/")
		cID, rID = strings.Trim(cID, "/"), strings.Trim(rID, "/")
		if cID == "" || strings.Contains(cID, "/") || (hasR && (rID == "" || strings.Contains(rID, "/"))) {
			return "", "", "", false
		}
		cleanNode := node.NormalizeID(rawNode)
		if node.IsLocal(cleanNode, selfID) {
			cleanNode = ""
		}
		return cleanNode, cID, rID, true
	case strings.HasPrefix(s, "vantaloom://sessions/"):
		rest := strings.TrimPrefix(s, "vantaloom://sessions/")
		cID, rID, hasR := strings.Cut(rest, "/rounds/")
		cID, rID = strings.Trim(cID, "/"), strings.Trim(rID, "/")
		if cID == "" || strings.Contains(cID, "/") || (hasR && (rID == "" || strings.Contains(rID, "/"))) {
			return "", "", "", false
		}
		return "", cID, rID, true
	default:
		return "", "", "", false
	}
}

// parsePromptRefs finds file / folder and conversation references, in order, without duplicates.
func parsePromptRefs(text string) []promptRef {
	type located struct {
		at  int
		ref promptRef
	}
	var found []located
	add := func(at int, body string) {
		if strings.HasPrefix(body, "chat:") {
			nID, id, title := parseChatRef(strings.TrimPrefix(body, "chat:"))
			if id != "" {
				found = append(found, located{at, promptRef{chat: true, nodeID: nID, value: id, title: title}})
			}
			return
		}
		if strings.HasPrefix(body, "vantaloom://machines/") || strings.HasPrefix(body, "vantaloom://sessions/") {
			if nID, cID, _, ok := parseSessionDeepLinkURI(body, ""); ok {
				found = append(found, located{at, promptRef{chat: true, nodeID: nID, value: cID}})
			}
			return
		}
		if strings.HasPrefix(body, "git:") {
			return // Git references are self-describing text; the agent reads them as written
		}
		found = append(found, located{at, promptRef{value: body}})
	}
	for _, m := range promptQuotedAtPattern.FindAllStringSubmatchIndex(text, -1) {
		add(m[4], text[m[4]:m[5]])
	}
	for _, m := range promptBareAtPattern.FindAllStringSubmatchIndex(text, -1) {
		body := text[m[4]:m[5]]
		// Bare form only for paths (contain a separator) and chat ids — never e-mails or @mentions.
		if strings.HasPrefix(body, "chat:") || strings.ContainsAny(body, `/\`) {
			add(m[4], body)
		}
	}
	// `@chat:"title · id"` (the bare pattern stops at the quote, so it is matched on its own).
	for _, m := range chatQuotedPattern.FindAllStringSubmatchIndex(text, -1) {
		add(m[4], "chat:"+text[m[4]:m[5]])
	}
	slices.SortStableFunc(found, func(a, b located) int { return a.at - b.at })
	seen := map[string]bool{}
	var out []promptRef
	for _, f := range found {
		key := fmt.Sprintf("%v|%s|%s", f.ref.chat, f.ref.nodeID, f.ref.value)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, f.ref)
	}
	return out
}

var chatQuotedPattern = regexp.MustCompile(`(^|\s)@chat:"([^"]+)"`)

// parseChatRef reads `title · id`, a bare id, `<nodeId>::<id>`, or a `vantaloom://...` session deep link.
func parseChatRef(body string) (nodeID, id, title string) {
	body = strings.Trim(strings.TrimSpace(body), `"`)
	rawTarget := body
	if i := strings.LastIndex(body, " · "); i >= 0 {
		rawTarget, title = strings.TrimSpace(body[i+len(" · "):]), strings.TrimSpace(body[:i])
	}
	if nID, cID, _, ok := parseSessionDeepLinkURI(rawTarget, ""); ok {
		return nID, cID, title
	}
	if idx := strings.Index(rawTarget, "::"); idx > 0 {
		return node.NormalizeID(rawTarget[:idx]), strings.TrimSpace(rawTarget[idx+2:]), title
	}
	return "", rawTarget, title
}

// promptReferences renders the blocks to append for the references in text ("" when there are none).
func (h *Handler) promptReferences(ctx context.Context, convID, text string, roots []string, scratchpad string) string {
	refs := parsePromptRefs(text)
	if len(refs) == 0 {
		return ""
	}
	var blocks []string
	var paths, chats, skipped, dropped int
	total := 0
	push := func(block string) {
		if total+len(block) > maxPromptInjectBytes {
			dropped++
			return
		}
		total += len(block)
		blocks = append(blocks, block)
	}
	for _, ref := range refs {
		if ref.chat {
			if chats >= maxPromptChatRefs {
				skipped++
				continue
			}
			chats++
			push(h.chatReferenceBlock(ctx, convID, ref, scratchpad))
			continue
		}
		if paths >= maxPromptPathRefs {
			skipped++
			continue
		}
		paths++
		push(pathReferenceBlock(ref.value, roots))
	}
	if skipped > 0 {
		blocks = append(blocks, fmt.Sprintf("<system-reminder>已忽略多余引用（超出上限：@路径 %d、@会话 %d）。</system-reminder>", maxPromptPathRefs, maxPromptChatRefs))
	}
	if dropped > 0 {
		blocks = append(blocks, fmt.Sprintf("<system-reminder>%d 处引用因总量超过 %dKB 被丢弃。</system-reminder>", dropped, maxPromptInjectBytes/1024))
	}
	return "\n\n" + strings.Join(blocks, "\n")
}

// pathReferenceBlock resolves a referenced path (absolute, or relative to one of the roots) and renders it.
func pathReferenceBlock(token string, roots []string) string {
	path, ok := resolveReferencedPath(token, roots)
	if !ok {
		return fmt.Sprintf("<system-reminder>@%s 不在本会话可访问的文件夹里，已忽略。</system-reminder>", token)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Sprintf("<system-reminder>@%s 读取失败：%v，已忽略。</system-reminder>", token, err)
	}
	if info.IsDir() {
		return dirReferenceBlock(path)
	}
	return fileReferenceBlock(path, info)
}

func resolveReferencedPath(token string, roots []string) (string, bool) {
	token = strings.TrimRight(strings.TrimSpace(token), `/\`)
	if token == "" {
		return "", false
	}
	if filepath.IsAbs(token) {
		clean := filepath.Clean(token)
		for _, r := range roots {
			if pathWithin(clean, r) {
				return clean, true
			}
		}
		return "", false
	}
	for _, r := range roots {
		cand := filepath.Join(r, filepath.FromSlash(token))
		if !pathWithin(cand, r) {
			continue
		}
		if _, err := os.Stat(cand); err == nil {
			return cand, true
		}
	}
	return "", false
}

func pathWithin(path, root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	p, r := comparablePath(filepath.Clean(path)), comparablePath(filepath.Clean(root))
	return p == r || strings.HasPrefix(p, strings.TrimRight(r, string(filepath.Separator))+string(filepath.Separator))
}

func comparablePath(p string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

func dirReferenceBlock(path string) string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return fmt.Sprintf("<system-reminder>@%s 读取失败：%v，已忽略。</system-reminder>", path, err)
	}
	lines := make([]string, 0, min(len(entries), maxPromptDirEntries)+1)
	for i, e := range entries {
		if i >= maxPromptDirEntries {
			lines = append(lines, fmt.Sprintf("（目录项过多，已截断到前 %d 项）", maxPromptDirEntries))
			break
		}
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		lines = append(lines, name)
	}
	if len(lines) == 0 {
		lines = append(lines, "（空目录）")
	}
	input, _ := json.Marshal(map[string]string{"command": "ls " + path})
	return fmt.Sprintf("<system-reminder>\nCalled the Shell tool with the following input: %s\nResult of calling the Shell tool:\n%s\n</system-reminder>",
		input, strings.Join(lines, "\n"))
}

func fileReferenceBlock(path string, info os.FileInfo) string {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Sprintf("<system-reminder>@%s 读取失败：%v，已忽略。</system-reminder>", path, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPromptFileBytes+1))
	if err != nil {
		return fmt.Sprintf("<system-reminder>@%s 读取失败：%v，已忽略。</system-reminder>", path, err)
	}
	byteTruncated := len(data) > maxPromptFileBytes
	if byteTruncated {
		data = data[:maxPromptFileBytes]
		if cut := bytes.LastIndexByte(data, '\n'); cut >= 0 {
			data = data[:cut] // drop the half line
		}
	}
	if filehistory.IsBinary(data) {
		return fmt.Sprintf("<system-reminder>@%s 是二进制文件（%d 字节，修改于 %s），未放入内容。</system-reminder>",
			path, info.Size(), info.ModTime().Local().Format("2006-01-02 15:04:05"))
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	lineTruncated := len(lines) > maxPromptFileLines
	if lineTruncated {
		lines = lines[:maxPromptFileLines]
	}
	var b strings.Builder
	for i, line := range lines {
		fmt.Fprintf(&b, "%6d\t%s\n", i+1, line)
	}
	body := strings.TrimRight(b.String(), "\n")
	if body == "" {
		body = "（空文件）"
	}
	if byteTruncated || lineTruncated {
		body += fmt.Sprintf("\n（内容过长，已截断到前 %d 行）", len(lines))
	}
	input, _ := json.Marshal(map[string]string{"file_path": path})
	return fmt.Sprintf("<system-reminder>\nCalled the Read tool with the following input: %s\nResult of calling the Read tool:\n%s\n</system-reminder>",
		input, body)
}

// chatReferenceBlock exports the referenced conversation's transcript into this conversation's scratchpad.
func (h *Handler) chatReferenceBlock(ctx context.Context, convID string, ref promptRef, scratchpad string) string {
	selfID := h.env.EffectiveNodeID()
	targetNode := strings.TrimSpace(ref.nodeID)
	isRemote := targetNode != "" && !node.IsLocal(targetNode, selfID)
	if !isRemote && ref.value == convID {
		return "<system-reminder>引用的是当前会话本身，已忽略。</system-reminder>"
	}
	loadCtx := ctx
	if isRemote {
		scope := h.authoritativeRemoteScope(ctx, convID)
		if !slices.Contains(scope.accessibleMachines, node.NormalizeID(targetNode)) {
			return fmt.Sprintf("<system-reminder>引用的远端会话「%s」（机器 %s）不在本会话可访问机器列表中，已忽略。</system-reminder>",
				firstNonBlankStr(ref.title, ref.value), targetNode)
		}
		targetNode = node.NormalizeID(targetNode)
		loadCtx = node.WithTargetNode(ctx, targetNode)
	}
	rounds, title, _, err := h.loadCanonicalRounds(loadCtx, ref.value, "")
	if err != nil {
		return fmt.Sprintf("<system-reminder>引用的会话「%s」读取失败：%v，已忽略。</system-reminder>", firstNonBlankStr(ref.title, ref.value), err)
	}
	if len(rounds) == 0 {
		return fmt.Sprintf("<system-reminder>引用的会话「%s」没有内容或不存在，已忽略。</system-reminder>", firstNonBlankStr(ref.title, ref.value))
	}
	title = firstNonBlankStr(title, ref.title, ref.value)
	transcript := renderTranscript(title, rounds)
	refIDHint := chatReferenceIDOnNode(targetNode, ref.value, selfID)
	if strings.TrimSpace(scratchpad) == "" {
		return fmt.Sprintf("<system-reminder>\n用户引用了会话「%s」。转写如下：\n%s\n%s\n</system-reminder>", title, textclip.Clip(transcript, 64*1024), refIDHint)
	}
	dir := filepath.Join(scratchpad, "references")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Sprintf("<system-reminder>引用的会话「%s」导出失败：%v，已忽略。</system-reminder>", title, err)
	}
	fileToken := ref.value
	if isRemote {
		fileToken = targetNode + "-" + ref.value
	}
	file := filepath.Join(dir, "chat-"+sanitizePathToken(fileToken)+".md")
	if err := os.WriteFile(file, []byte(transcript), 0o644); err != nil {
		return fmt.Sprintf("<system-reminder>引用的会话「%s」导出失败：%v，已忽略。</system-reminder>", title, err)
	}
	return fmt.Sprintf("<system-reminder>\n用户引用了会话「%s」（%d 轮）。它的完整转写已导出到：\n%s\n用文件读取工具阅读这个文件来了解那段会话。\n%s\n</system-reminder>",
		title, len(rounds), file, refIDHint)
}

func chatReferenceID(id string) string {
	return chatReferenceIDOnNode("", id, node.LocalID)
}

func chatReferenceIDOnNode(nodeID, id, selfID string) string {
	link := formatSessionDeepLink(nodeID, id, "", selfID)
	if strings.TrimSpace(nodeID) != "" && !node.IsLocal(nodeID, selfID) {
		return fmt.Sprintf("它的会话 id 是 %s（所在机器：%s）：vantaloom_session_* 工具带上 machine=%q 与 session_id=%q 使用；"+
			"在回复里链接它写作 [标题](%s)。", id, nodeID, nodeID, id, link)
	}
	return fmt.Sprintf("它的会话 id 是 %s：vantaloom_session_* 工具（读记录、发消息、fork、改名、归档）直接用这个 id；"+
		"在回复里链接它写作 [标题](%s)。", id, link)
}

func renderTranscript(title string, rounds []*acphostv1.CanonicalRound) string {
	lines := []string{"# " + title, "", fmt.Sprintf("（导出于 %s）", time.Now().Format("2006-01-02 15:04:05")), ""}
	for i, r := range rounds {
		lines = append(lines, fmt.Sprintf("## 第 %d 轮", i+1), "")
		for _, it := range r.GetItems() {
			switch it.GetKind() {
			case "user":
				lines = append(lines, "**用户：**", it.GetText(), "")
			case "assistant":
				lines = append(lines, "**回复：**", it.GetText(), "")
			case "tool":
				lines = append(lines, fmt.Sprintf("- 工具 `%s` %s", it.GetToolName(), textclip.Clip(it.GetArgumentsJson(), 300)))
			}
		}
		lines = append(lines, "")
		if len(lines) > maxPromptTranscriptLines {
			lines = append(lines[:maxPromptTranscriptLines], fmt.Sprintf("（转写过长，已截断到前 %d 行）", maxPromptTranscriptLines))
			break
		}
	}
	return strings.Join(lines, "\n")
}

func firstNonBlankStr(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
