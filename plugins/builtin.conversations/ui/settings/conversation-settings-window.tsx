// 会话设置弹窗：框架 + 「会话概览」一页。别的页都由插件经贡献列表
// CONVERSATION_SETTINGS_PAGES 登记（比如 acp 的「生效参数与漂移对比」「ACP 插件与身份」「会话数据」）：`group: "main"` 的和概览
// 排在细线上面（概览的 order 是 OVERVIEW_ORDER），其余排在细线下面。

import * as React from "react"
import { ArrowUpRightIcon, CheckIcon, CopyIcon, FolderIcon, GitForkIcon, InfoIcon } from "lucide-react"
import { useContributions, useWorkbench } from "@vantaloom/workbench-kernel"

import { Button } from "@vantaloom/ui/components/button"
import { Input } from "@vantaloom/ui/components/input"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"

import {
  useConversation,
  useConversationList,
  useConversations,
} from "../modules/conversation-data/api"
import {
  SettingsWindow,
  type SettingsWindowGroup,
  type SettingsWindowPage,
} from "@vantaloom/plugin-sdk/plugins/settings/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import type { ConversationSettingsSectionId } from "../modules/conversation-settings/api"
import {
  closeConversationSettings,
  setConversationSettingsSection,
  useConversationSettingsDialogState,
} from "./dialog-store"
import { CONVERSATION_SETTINGS_PAGES, type ConversationSettingsPageEntry } from "../modules/conversation-settings/extension-points"
import { NS } from "./i18n"
import {
  ConversationSettingsCard,
  ConversationSettingsRow,
  formatConversationSettingsTime,
} from "./settings-cards"

/** 「会话概览」在细线上面那一组里的位置（插件登记 `group: "main"` 的页按 order 排在它前后）。 */
const OVERVIEW_ORDER = 30

function formatByteSize(bytes: number | undefined): string {
  const n = bytes ?? 0
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(2)} MB`
}

function parseForkSourceId(forkSpecJson: string | undefined, parentId: string | undefined): string | undefined {
  if (forkSpecJson) {
    try {
      const parsed = JSON.parse(forkSpecJson) as { sourceConversationId?: string }
      if (parsed?.sourceConversationId?.trim()) {
        return parsed.sourceConversationId.trim()
      }
    } catch {
      // ignore malformed JSON
    }
  }
  return parentId?.trim() || undefined
}

export function ConversationSettingsDialogHost() {
  const dialog = useConversationSettingsDialogState()
  const lastConvIdRef = React.useRef<string | null>(null)
  if (dialog.conversationId) {
    lastConvIdRef.current = dialog.conversationId
  }
  const targetId = dialog.conversationId ?? lastConvIdRef.current
  if (!targetId) return null

  return (
    <ConversationSettingsModalInner
      conversationId={targetId}
      open={dialog.open}
      section={dialog.section}
    />
  )
}

function ConversationSettingsModalInner({
  conversationId,
  open,
  section,
}: {
  conversationId: string
  open: boolean
  /** null = 左栏第一页。 */
  section: ConversationSettingsSectionId | null
}) {
  const ctx = useWorkbench()
  const _t = useT(NS)
  const conversations = useConversations()
  const allConversations = useConversationList()
  const snapshot = useConversation(conversationId)
  const record =
    allConversations.find((c) => c.id === conversationId) ?? snapshot.record

  const pages = useContributions<ConversationSettingsPageEntry>(CONVERSATION_SETTINGS_PAGES)
  const groups = React.useMemo<SettingsWindowGroup[]>(() => {
    const toPage = (page: ConversationSettingsPageEntry): SettingsWindowPage => ({
      id: page.id,
      label: page.label,
      icon: page.icon,
      description: page.description,
      mode: "scroll",
      render: () => page.render({ conversationId }),
    })
    const byOrder = (a: { order?: number }, b: { order?: number }) => (a.order ?? 100) - (b.order ?? 100)
    const overview: { order: number; page: SettingsWindowPage } = {
      order: OVERVIEW_ORDER,
      page: {
        id: "overview",
        label: _t("nav.overview"),
        icon: InfoIcon,
        description: _t("nav.overviewDesc"),
        mode: "scroll",
        render: () => (
          <ConversationOverviewPage
            record={record}
            totalRounds={record.roundCount ?? snapshot.totalRounds ?? 0}
            totalEvents={record.eventCount ?? snapshot.events.length}
            allConversations={allConversations}
            onRename={(nextTitle) =>
              conversations.update(conversationId, { title: nextTitle })
            }
            onJumpToConversation={(targetConvId) => {
              closeConversationSettings()
              ctx.shell.navigate(`/conversations/${targetConvId}`)
            }}
          />
        ),
      },
    }
    const main = [
      ...pages.filter((page) => page.group === "main").map((page) => ({ order: page.order ?? 100, page: toPage(page) })),
      overview,
    ].sort(byOrder)
    const more = pages.filter((page) => page.group !== "main").sort(byOrder).map(toPage)
    return [
      { id: "main", items: main.map((item) => item.page) },
      ...(more.length > 0 ? [{ id: "contributed", items: more }] : []),
    ]
  }, [
    pages,
    _t,
    allConversations,
    conversationId,
    conversations,
    ctx,
    record,
    snapshot.events.length,
    snapshot.totalRounds,
  ])

  return (
    <SettingsWindow
      open={open}
      section={section ?? ""}
      groups={groups}
      title={_t("window.title")}
      subtitle={record.title}
      searchPlaceholder={_t("window.searchPlaceholder")}
      contentKey={conversationId}
      headerAction={
        <Button
          type="button"
          variant="ghost"
          size="xs"
          onClick={() => {
            closeConversationSettings()
            ctx.shell.navigate(`/conversations/${conversationId}`)
          }}
        >
          {_t("window.enterConversation")}
          <ArrowUpRightIcon className="size-3.5" />
        </Button>
      }
      onSectionChange={(next) =>
        setConversationSettingsSection(next as ConversationSettingsSectionId)
      }
      onClose={closeConversationSettings}
    />
  )
}

function ConversationOverviewPage({
  record,
  totalRounds,
  totalEvents,
  allConversations,
  onRename,
  onJumpToConversation,
}: {
  record: ReturnType<typeof useConversationList>[number]
  totalRounds: number
  totalEvents: number
  allConversations: ReturnType<typeof useConversationList>
  onRename: (nextTitle: string) => void
  onJumpToConversation: (id: string) => void
}) {
  const _t = useT(NS)
  const [titleDraft, setTitleDraft] = React.useState(record.title)
  const [copiedId, setCopiedId] = React.useState(false)

  React.useEffect(() => {
    setTitleDraft(record.title)
  }, [record.title])

  const forkSourceId = parseForkSourceId(record.forkSpecJson, record.parentConversationId)
  const forkSourceConv = forkSourceId
    ? allConversations.find((c) => c.id === forkSourceId)
    : undefined

  return (
    <div className="flex flex-col gap-6">
      <ConversationSettingsCard title={_t("overview.cardIdentity")}>
        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("overview.titleLabel")}</span>
          <Input
            value={titleDraft}
            onChange={(e) => setTitleDraft(e.target.value)}
            onBlur={() => {
              const clean = titleDraft.trim()
              if (clean && clean !== record.title) {
                onRename(clean)
              } else if (!clean) {
                setTitleDraft(record.title)
              }
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter") e.currentTarget.blur()
            }}
            className="h-8 w-80"
          />
        </ConversationSettingsRow>

        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("overview.idLabel")}</span>
          <div className="flex items-center gap-2">
            <code className="rounded-md bg-foreground/[0.05] px-2 py-1 font-mono text-label text-foreground">
              {record.id}
            </code>
            <Hint
              label={copiedId ? _t("overview.copiedId") : _t("overview.copyId")}
              side="top"
            >
              <button
                type="button"
                aria-label={_t("overview.copyId")}
                onClick={() => {
                  void copyTextToClipboard(record.id).then((ok) => {
                    if (ok) {
                      setCopiedId(true)
                      setTimeout(() => setCopiedId(false), 1500)
                    }
                  })
                }}
                className="grid size-7 place-items-center rounded-md border border-border text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
              >
                {copiedId ? (
                  <CheckIcon className="size-3.5 text-success-ink" />
                ) : (
                  <CopyIcon className="size-3.5" />
                )}
              </button>
            </Hint>
          </div>
        </ConversationSettingsRow>

        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("overview.nodeLabel")}</span>
          <span className="font-mono text-label text-muted-foreground">
            {record.machine || _t("overview.nodeLocal")}
          </span>
        </ConversationSettingsRow>

        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("overview.createdAtLabel")}</span>
          <span className="text-label text-muted-foreground tabular-nums">
            {formatConversationSettingsTime(record.createdAt)}
          </span>
        </ConversationSettingsRow>

        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("overview.updatedAtLabel")}</span>
          <span className="text-label text-muted-foreground tabular-nums">
            {formatConversationSettingsTime(record.updatedAt)}
          </span>
        </ConversationSettingsRow>

        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("overview.statsLabel")}</span>
          <span className="text-label text-muted-foreground tabular-nums">
            {_t("overview.statsValue", {
              rounds: String(totalRounds),
              events: String(totalEvents),
              size: formatByteSize(record.totalVolume),
            })}
          </span>
        </ConversationSettingsRow>
      </ConversationSettingsCard>

      <ConversationSettingsCard title={_t("overview.cardWorkspaces")}>
        {record.workspaceRoots && record.workspaceRoots.length > 0 ? (
          record.workspaceRoots.map((root) => (
            <ConversationSettingsRow key={root}>
              <div className="flex min-w-0 items-center gap-2.5">
                <FolderIcon className="size-4 shrink-0 text-muted-foreground" />
                <span className="truncate font-mono text-label text-foreground">{root}</span>
              </div>
            </ConversationSettingsRow>
          ))
        ) : (
          <ConversationSettingsRow>
            <span className="text-body text-muted-foreground">
              {_t("overview.noWorkspaces")}
            </span>
          </ConversationSettingsRow>
        )}
      </ConversationSettingsCard>

      <ConversationSettingsCard title={_t("overview.cardLineage")}>
        {forkSourceId ? (
          <ConversationSettingsRow>
            <div className="flex min-w-0 items-center gap-2.5">
              <GitForkIcon className="size-4 shrink-0 text-muted-foreground" />
              <span className="shrink-0 text-body text-muted-foreground">
                {_t("overview.lineageSourceLabel")}
              </span>
              <span className="truncate text-body font-medium text-foreground">
                {forkSourceConv ? forkSourceConv.title : forkSourceId}
              </span>
              <code className="shrink-0 rounded-sm bg-foreground/[0.05] px-1.5 py-0.5 font-mono text-micro text-muted-foreground">
                {forkSourceId}
              </code>
            </div>
            {forkSourceConv ? (
              <Button
                type="button"
                variant="outline"
                size="xs"
                onClick={() => onJumpToConversation(forkSourceId)}
              >
                {_t("overview.jumpToSource")}
              </Button>
            ) : null}
          </ConversationSettingsRow>
        ) : (
          <ConversationSettingsRow>
            <span className="text-body text-muted-foreground">{_t("overview.noLineage")}</span>
          </ConversationSettingsRow>
        )}
      </ConversationSettingsCard>
    </div>
  )
}
