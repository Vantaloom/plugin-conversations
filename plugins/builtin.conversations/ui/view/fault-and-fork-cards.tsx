import * as React from "react"
import {
  AlertTriangleIcon,
  LoaderCircleIcon,
  RotateCcwIcon,
  Trash2Icon,
  WrenchIcon,
} from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { toast } from "@vantaloom/ui/components/sonner"
import { useWorkbench } from "@vantaloom/workbench-kernel"
import {
  type ConversationRecoveryAction,
  useConversations,
} from "../modules/conversation-data/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"

export function ConversationForkRunningCard({
  pct,
  stageLabel,
}: {
  pct: number
  stageLabel?: string
}) {
  const _t = useT(NS)
  const clamped = Math.max(5, Math.min(99, pct || 12))
  return (
    <div className="flex size-full items-center justify-center p-6">
      <div className="flex w-full max-w-sm flex-col gap-2.5 rounded-xl border border-border bg-card p-4 shadow-xs">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <LoaderCircleIcon className="size-4 shrink-0 animate-spin text-primary" />
            <span className="text-body font-medium text-foreground">
              {_t("fork.runningTitle", { pct: clamped })}
            </span>
          </div>
          {stageLabel ? (
            <span className="font-mono text-caption text-muted-foreground">
              {stageLabel}
            </span>
          ) : null}
        </div>
        <div
          role="progressbar"
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={clamped}
          className="h-1 w-full overflow-hidden rounded-full bg-muted"
        >
          <div
            className="h-full rounded-full bg-primary transition-[width] duration-400"
            style={{ width: `${clamped}%` }}
          />
        </div>
      </div>
    </div>
  )
}

export function ConversationFaultIsolationCard({
  conversationId,
  canRetryFork,
  errorMessage,
  onRecovered,
}: {
  conversationId: string
  canRetryFork: boolean
  errorMessage?: string
  onRecovered?: () => void
}) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const conversations = useConversations()
  const [busyAction, setBusyAction] =
    React.useState<ConversationRecoveryAction | null>(null)

  const runAction = React.useCallback(
    async (action: ConversationRecoveryAction) => {
      if (busyAction) return
      setBusyAction(action)
      try {
        if (conversations.recoverConversation) {
          await conversations.recoverConversation(conversationId, action)
        } else if (action === "force_delete") {
          void conversations.deleteConversation(conversationId)
        }
        if (action === "force_delete") {
          ctx.shell.navigate("/factory/overview")
          return
        }
        onRecovered?.()
      } catch (err) {
        toast.error(err instanceof Error ? err.message : String(err))
      } finally {
        setBusyAction(null)
      }
    },
    [busyAction, conversationId, conversations, ctx.shell, onRecovered]
  )

  return (
    <div
      data-testid="conversation-fault-isolation"
      className="flex size-full items-center justify-center p-6"
    >
      <div className="flex w-full max-w-md flex-col gap-3.5 rounded-xl border border-border bg-card p-4 shadow-xs">
        <div className="flex items-center gap-2 text-body font-semibold text-foreground">
          <AlertTriangleIcon className="size-4 shrink-0 text-warning-ink" />
          <span>{_t("fault.title")}</span>
        </div>
        <div className="rounded-lg bg-muted/50 px-3 py-2 font-mono text-label text-muted-foreground break-words">
          {errorMessage || _t("fault.unknownError")}
        </div>
        <div className="flex items-center justify-end gap-2">
          {canRetryFork ? (
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={busyAction !== null}
              onClick={() => void runAction("retry_fork")}
            >
              <RotateCcwIcon />
              {busyAction === "retry_fork"
                ? _t("fault.busy")
                : _t("fault.retryFork")}
            </Button>
          ) : null}
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={busyAction !== null}
            onClick={() => void runAction("salvage_minimal")}
          >
            <WrenchIcon />
            {busyAction === "salvage_minimal"
              ? _t("fault.busy")
              : _t("fault.salvage")}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="destructive"
            disabled={busyAction !== null}
            onClick={() => void runAction("force_delete")}
          >
            <Trash2Icon />
            {busyAction === "force_delete"
              ? _t("fault.busy")
              : _t("fault.safeDelete")}
          </Button>
        </div>
      </div>
    </div>
  )
}

export class ConversationFaultBoundary extends React.Component<
  { conversationId: string; children: React.ReactNode },
  { caughtError: string | null }
> {
  state: { caughtError: string | null } = { caughtError: null }

  static getDerivedStateFromError(err: unknown): { caughtError: string } {
    const msg =
      err instanceof Error ? err.message : String(err ?? "Render error")
    return { caughtError: msg }
  }

  componentDidUpdate(prevProps: { conversationId: string }) {
    if (
      prevProps.conversationId !== this.props.conversationId &&
      this.state.caughtError !== null
    ) {
      this.setState({ caughtError: null })
    }
  }

  render() {
    if (this.state.caughtError !== null) {
      return (
        <ConversationFaultIsolationCard
          conversationId={this.props.conversationId}
          canRetryFork={false}
          errorMessage={this.state.caughtError}
          onRecovered={() => this.setState({ caughtError: null })}
        />
      )
    }
    return this.props.children
  }
}
