// 「…」会话菜单内置的分区、条目与底部统计行：
//   · 主操作：归档 / 取消归档、停止会话（单击标题即可重命名，不重复放重命名；移除新建子会话与打开方式）；
//   · 复制：补全会话 ID、整段对话 Markdown、最后一条回复；尚未接入分享路由的「会话链接」置灰；
//   · 更多：从最新一轮分叉、真实导出 Markdown 文件下载（移除重复的归档）；
//   · 反馈 / 上报 / 用量上限 / 会话洞察：当前尚未制作，统一置灰；
//   · 底部统计：「用户消息数量」；资源占用（CPU / 内存 / GPU，实测）由任务管理器插件往同一个列表里贡献。

import {
  ArchiveIcon,
  ArchiveRestoreIcon,
  ChartLineIcon,
  CircleXIcon,
  CopyIcon,
  DownloadIcon,
  EllipsisIcon,
  FlagIcon,
  GaugeIcon,
  MessageSquareHeartIcon,
} from "lucide-react"

import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"

import type { ConversationSnapshot } from "../modules/conversation-data/api"
import {
  CONVERSATION_SLOTS,
  SESSION_SECTIONS,
  type SessionActionContext,
  type SessionActionEntry,
  type SessionMenuSectionEntry,
  type SessionStatEntry,
} from "../modules/conversation/extension-points"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { MESSAGES, NS } from "./i18n"

export const BUILTIN_SESSION_SECTIONS: SessionMenuSectionEntry[] = [
  { id: SESSION_SECTIONS.main, order: 10, kind: "items" },
  { id: SESSION_SECTIONS.copy, order: 30, kind: "submenu", label: MESSAGES.zh["section.copy"], icon: <CopyIcon /> },
  // 「更多」末尾放插件的 headerMenu 插槽。
  {
    id: SESSION_SECTIONS.more,
    order: 40,
    kind: "submenu",
    label: MESSAGES.zh["section.more"],
    icon: <EllipsisIcon />,
    slot: CONVERSATION_SLOTS.headerMenu,
  },
  { id: SESSION_SECTIONS.feedback, order: 50, kind: "items", separatorBefore: true },
  { id: SESSION_SECTIONS.insight, order: 60, kind: "items", separatorBefore: true },
]

const noop = (_c: SessionActionContext) => {}

const copy = (label: string, text: string) =>
  void copyTextToClipboard(text).then((ok) =>
    ok ? toast(t(NS, "toast.copiedWhat", { what: label })) : toast.error(t(NS, "toast.copyFailed"))
  )

function transcriptBody(snapshot: ConversationSnapshot): string {
  return snapshot.events
    .filter((event) => (event.kind === "user" || event.kind === "assistant") && event.title.trim())
    .map((event) =>
      event.kind === "user"
        ? t(NS, "transcript.userPrefix", { title: event.title.trim() })
        : event.title.trim()
    )
    .join("\n\n")
}

function fullTranscriptMarkdown(snapshot: ConversationSnapshot): string {
  const body = transcriptBody(snapshot)
  if (!body) return ""
  const heading = (snapshot.record.title || "Conversation").trim()
  return `# ${heading}\n\n${body}\n`
}

function lastAssistantReply(snapshot: ConversationSnapshot): string {
  const found = [...snapshot.events]
    .reverse()
    .find((event) => event.kind === "assistant" && event.title.trim())
  return found?.title.trim() ?? ""
}

function downloadMarkdownFile(filename: string, content: string): void {
  if (typeof document === "undefined") return
  const blob = new Blob([content], { type: "text/markdown;charset=utf-8" })
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement("a")
  anchor.href = url
  anchor.download = filename
  document.body.appendChild(anchor)
  anchor.click()
  anchor.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export const BUILTIN_SESSION_ACTIONS: SessionActionEntry[] = [
  {
    id: "archive",
    section: SESSION_SECTIONS.main,
    order: 10,
    label: (c) =>
      c.snapshot.record.archived ? t(NS, "action.unarchive") : t(NS, "action.archive"),
    icon: <ArchiveIcon />,
    run: (c) => {
      const nextArchived = !c.snapshot.record.archived
      c.ctx.conversations.update(c.snapshot.record.id, {
        archived: nextArchived,
        pinned: false,
      })
    },
  },
  {
    id: "stop",
    section: SESSION_SECTIONS.main,
    order: 20,
    label: MESSAGES.zh["action.stop"],
    icon: <CircleXIcon />,
    destructive: true,
    disabled: (c) => !c.snapshot.running,
    info: MESSAGES.zh["action.stopInfo"],
    run: (c) => c.ctx.conversations.stop(c.snapshot.record.id),
  },

  // ── 复制 ──────────────────────────────────────────────────────────────────
  {
    id: "link",
    section: SESSION_SECTIONS.copy,
    order: 10,
    label: MESSAGES.zh["action.copyLink"],
    // Web 独立会话分享链接尚未制作，置灰等待接入
    disabled: () => true,
    run: noop,
  },
  {
    id: "id",
    section: SESSION_SECTIONS.copy,
    order: 20,
    label: MESSAGES.zh["action.copyId"],
    disabled: (c) => !c.snapshot.record.id,
    run: (c) => copy(t(NS, "action.copyId"), c.snapshot.record.id),
  },
  {
    id: "md",
    section: SESSION_SECTIONS.copy,
    order: 30,
    label: MESSAGES.zh["action.copyMarkdown"],
    disabled: (c) => transcriptBody(c.snapshot).length === 0,
    run: (c) => copy(t(NS, "action.copyTranscriptLabel"), fullTranscriptMarkdown(c.snapshot)),
  },
  {
    id: "last",
    section: SESSION_SECTIONS.copy,
    order: 40,
    label: MESSAGES.zh["action.copyLastReply"],
    disabled: (c) => lastAssistantReply(c.snapshot).length === 0,
    run: (c) => copy(t(NS, "action.copyLastReply"), lastAssistantReply(c.snapshot)),
  },

  // ── 更多 ──────────────────────────────────────────────────────────────────
  {
    id: "export",
    section: SESSION_SECTIONS.more,
    order: 20,
    label: MESSAGES.zh["action.exportMarkdown"],
    icon: <DownloadIcon />,
    disabled: (c) => transcriptBody(c.snapshot).length === 0,
    run: (c) => {
      const md = fullTranscriptMarkdown(c.snapshot)
      if (!md) return
      const safeTitle = (c.snapshot.record.title || c.snapshot.record.id || "conversation")
        .replace(/[\\/:*?"<>|]+/g, "-")
        .trim()
      const fileName = `${safeTitle || "conversation"}.md`
      downloadMarkdownFile(fileName, md)
      toast(t(NS, "toast.exportedMarkdown", { name: fileName }))
    },
  },

  // ── 反馈 / 上报 / 用量上限 / 会话洞察（尚未制作，统一置灰） ─────────────────
  {
    id: "feedback",
    section: SESSION_SECTIONS.feedback,
    order: 10,
    label: MESSAGES.zh["action.feedback"],
    icon: <MessageSquareHeartIcon />,
    disabled: () => true,
    run: noop,
  },
  {
    id: "report",
    section: SESSION_SECTIONS.feedback,
    order: 20,
    label: MESSAGES.zh["action.report"],
    icon: <FlagIcon />,
    disabled: () => true,
    run: noop,
  },

  {
    id: "limits",
    section: SESSION_SECTIONS.insight,
    order: 10,
    label: MESSAGES.zh["action.limits"],
    icon: <GaugeIcon />,
    disabled: () => true,
    run: noop,
  },
  {
    id: "insights",
    section: SESSION_SECTIONS.insight,
    order: 20,
    label: MESSAGES.zh["action.insights"],
    icon: <ChartLineIcon />,
    disabled: () => true,
    run: noop,
  },
]

// 保留导入图标备用（取消归档图标）
void ArchiveRestoreIcon

function countUserMessages(snapshot: ConversationSnapshot): number {
  const loadedUserCount = snapshot.events.filter((event) => event.kind === "user").length
  return Math.max(
    snapshot.record.roundCount ?? 0,
    snapshot.totalRounds ?? 0,
    loadedUserCount
  )
}

export const BUILTIN_SESSION_STATS: SessionStatEntry[] = [
  {
    id: "user-messages",
    order: 10,
    label: MESSAGES.zh["stat.userMessages"],
    value: countUserMessages,
  },
]
