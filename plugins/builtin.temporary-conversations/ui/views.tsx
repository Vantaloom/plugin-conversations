// 临时会话插件挂到别处的几块界面：会话名后面的剩余时间、会话菜单里的「转为正式会话」、新建菜单智能体项右键里的
// 「新建临时会话」、存储页上的清理天数。

import * as React from "react"
import { CircleAlertIcon, Loader2Icon, TimerIcon, TimerOffIcon } from "lucide-react"

import { Input } from "@vantaloom/ui/components/input"
import { SettingsCard, SettingsRow, SettingsRowLabel } from "@vantaloom/ui/components/settings-card"
import { toast } from "@vantaloom/ui/components/sonner"
import { cn } from "@vantaloom/ui/lib/utils"
import { useWorkbench } from "@vantaloom/workbench-kernel"
import { useConversations } from "../../builtin.conversations/ui/modules/conversation-data/api"
import type { AgentRuntimeItemMenuContext, ConversationMenuContext } from "../../builtin.conversations/ui/modules/conversation-list/extension-points"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { type BadgeView, daysText, parseDays, THRESHOLD_DAYS_MAX, THRESHOLD_DAYS_MIN } from "./countdown"
import { NS } from "./i18n"
import { TemporarySettingsClient } from "./settings-client"
import type { TemporaryStore } from "./temporary-store"

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

function useBadge(store: TemporaryStore, conversationId: string): BadgeView | null {
  const get = React.useCallback(() => store.badge(conversationId), [store, conversationId])
  return React.useSyncExternalStore(store.subscribe, get, get)
}

function useIsTemporary(store: TemporaryStore, conversationId: string): boolean {
  const get = React.useCallback(() => store.isTemporary(conversationId), [store, conversationId])
  return React.useSyncExternalStore(store.subscribe, get, get)
}

/** 会话名后面：与字同高的计时图标 + 剩余（天 / 小时）；到期还没清理只有图标；没清理成功换成警告图标。悬停写清楚。 */
export function TemporaryBadge({ store, conversationId }: { store: TemporaryStore; conversationId: string }) {
  const _t = useT(NS)
  const view = useBadge(store, conversationId)
  if (!view) return null
  let text = ""
  let hint = ""
  switch (view.kind) {
    case "days":
      text = _t("badge.days", { n: view.value })
      hint = _t(view.value === 1 ? "hint.day" : "hint.days", { n: view.value })
      break
    case "hours":
      text = _t("badge.hours", { n: view.value })
      hint = _t(view.value === 1 ? "hint.hour" : "hint.hours", { n: view.value })
      break
    case "expired":
      hint = _t("hint.expired")
      break
    case "failed": {
      const key = `reason.${view.code}`
      const reason =
        view.code === "running"
          ? _t("reason.running")
          : ["terminals", "commands", "check-failed", "close-failed", "delete-failed"].includes(view.code)
            ? _t(key, { detail: view.detail })
            : [view.code, view.detail].filter(Boolean).join(": ")
      hint = _t("hint.failed", { reason })
      break
    }
    case "unknown":
      hint = view.error ? _t("hint.unknownWith", { error: view.error }) : _t("hint.unknown")
      break
  }
  const failed = view.kind === "failed"
  return (
    <Hint label={hint}>
      <span
        role="img"
        aria-label={_t("badge.label")}
        className={cn(
          "inline-flex shrink-0 items-center gap-0.5 text-muted-foreground",
          failed && "text-warning-ink"
        )}
      >
        {failed ? <CircleAlertIcon className="size-[1em]" /> : <TimerIcon className="size-[1em]" />}
        {text ? <span className="text-caption leading-none tabular-nums">{text}</span> : null}
      </span>
    </Hint>
  )
}

/** 会话的「…」/ 右键菜单：「转为正式会话」（只对临时会话出现）。 */
export function MakePermanentItem({ store, conversation, Item }: ConversationMenuContext & { store: TemporaryStore }) {
  const _t = useT(NS)
  const conversations = useConversations()
  const temporary = useIsTemporary(store, conversation.id)
  if (!temporary) return null
  return (
    <Item onSelect={() => conversations.update(conversation.id, { temporary: false })}>
      <TimerOffIcon />
      <span className="flex-1">{_t("action.makePermanent")}</span>
    </Item>
  )
}

/** 新建菜单里智能体项的右键菜单：「新建临时会话」（同左键一样建好打开，只是临时的）。 */
export function NewTemporaryItem({ pick, Item }: AgentRuntimeItemMenuContext) {
  const _t = useT(NS)
  return (
    <Item onSelect={() => pick({ temporary: true })}>
      <TimerIcon />
      <span className="flex-1">{_t("action.newTemporary")}</span>
    </Item>
  )
}

/** 「设置 → 存储」里的「临时会话」卡：清理天数（本机），失焦 / 回车即存，存完立刻按新天数清理一遍。 */
export function ThresholdCard({
  client: _rootClient,
  store,
}: {
  client?: TemporarySettingsClient
  store: TemporaryStore
}) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const activeNode = ctx.backend?.nodeId || "local"
  const client = React.useMemo(() => new TemporarySettingsClient(ctx), [ctx])
  const [minutes, setMinutes] = React.useState<number | null>(null)
  const [error, setError] = React.useState<string | null>(null)
  const [draft, setDraft] = React.useState("")

  React.useEffect(() => {
    let disposed = false
    client.thresholdMinutes(activeNode).then(
      (m) => {
        if (disposed) return
        setMinutes(m)
        setDraft(daysText(m))
      },
      (err: unknown) => !disposed && setError(errorText(err))
    )
    return () => {
      disposed = true
    }
  }, [activeNode, client])

  const label = _t("field.days")
  const commit = () => {
    if (minutes === null || draft.trim() === daysText(minutes)) return
    const next = parseDays(draft)
    if (next === null) {
      toast.error(_t("error.range", { field: label, min: THRESHOLD_DAYS_MIN, max: THRESHOLD_DAYS_MAX }))
      setDraft(daysText(minutes))
      return
    }
    const prev = minutes
    setMinutes(next)
    client.saveThresholdMinutes(next).then(
      (saved) => {
        setMinutes(saved)
        setDraft(daysText(saved))
        store.setNodeThreshold(activeNode, saved)
      },
      (err: unknown) => {
        setMinutes(prev)
        setDraft(daysText(prev))
        toast.error(errorText(err))
      }
    )
  }

  return (
    <SettingsCard title={_t("card.title")}>
      {error ? (
        <SettingsRow>
          <span className="min-w-0 text-label text-destructive">{error}</span>
        </SettingsRow>
      ) : minutes === null ? (
        <SettingsRow>
          <span className="flex items-center gap-2 text-label text-muted-foreground">
            <Loader2Icon className="size-4 animate-spin" />
            {_t("state.loading")}
          </span>
        </SettingsRow>
      ) : (
        <SettingsRow>
          <SettingsRowLabel>{label}</SettingsRowLabel>
          <div className="flex shrink-0 items-center gap-2">
            <Input
              type="number"
              min={THRESHOLD_DAYS_MIN}
              max={THRESHOLD_DAYS_MAX}
              step={1}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              onBlur={commit}
              onKeyDown={(e) => e.key === "Enter" && commit()}
              aria-label={label}
              className="h-8 w-24 text-right tabular-nums"
            />
            <span className="min-w-12 text-label text-muted-foreground">{_t("unit.days")}</span>
          </div>
        </SettingsRow>
      )}
    </SettingsCard>
  )
}
