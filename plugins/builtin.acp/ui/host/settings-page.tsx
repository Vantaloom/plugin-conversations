import * as React from "react"
import {
  AlertTriangleIcon,
  CheckCircle2Icon,
  ChevronRightIcon,
  RefreshCwIcon,
  SettingsIcon,
} from "lucide-react"
import { useWorkbench } from "@vantaloom/workbench-kernel"

import { Button } from "@vantaloom/ui/components/button"
import { toast } from "@vantaloom/ui/components/sonner"
import { cn } from "@vantaloom/ui/lib/utils"

import { SETTINGS_DIALOG_IDS, SETTINGS_EVENTS } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { AgentRowMenu } from "./adapter-page/agent-row-menu"
import { AcpCustomAgentEditor } from "./adapter-settings-page"
import {
  RuntimeBrandIcon,
  useAgentRuntimeList,
  useAgentRuntimes,
} from "../modules/acp/api"
import { NS } from "./i18n"

function SettingsCard({
  title,
  meta,
  action,
  children,
}: {
  title: string
  meta?: React.ReactNode
  action?: React.ReactNode
  children: React.ReactNode
}) {
  return (
    <section className="overflow-hidden rounded-xl border border-border">
      <div className="flex h-11 items-center justify-between gap-3 border-b border-border px-4">
        <div className="flex min-w-0 items-baseline gap-2.5">
          <h3 className="text-body font-semibold text-foreground">{title}</h3>
          {meta ? (
            <span className="truncate font-mono text-label text-muted-foreground">{meta}</span>
          ) : null}
        </div>
        {action ? <div className="flex shrink-0 items-center gap-1.5">{action}</div> : null}
      </div>
      <div className="flex flex-col">{children}</div>
    </section>
  )
}

function SettingsRow({
  children,
  className,
}: {
  children: React.ReactNode
  className?: string
}) {
  return (
    <div
      className={cn(
        "flex min-h-12 items-center justify-between gap-4 border-b border-border px-4 py-2 last:border-b-0",
        className
      )}
    >
      {children}
    </div>
  )
}

const NOOP_UNSUB = () => () => {}

export function AcpSettingsPage() {
  const ctx = useWorkbench()
  const _t = useT(NS)
  const service = useAgentRuntimes()
  const runtimes = useAgentRuntimeList()
  const loadError = React.useSyncExternalStore(
    React.useCallback(
      (fn: () => void) => (service?.subscribe ? service.subscribe(fn) : NOOP_UNSUB()),
      [service]
    ),
    () => service?.lastError?.() ?? null,
    () => null
  )
  const [refreshing, setRefreshing] = React.useState(false)
  const [editingDerivedId, setEditingDerivedId] = React.useState<string | null>(null)
  const [deletingId, setDeletingId] = React.useState<string | null>(null)

  const primaryAdapters = React.useMemo(
    () => runtimes.filter((r) => !r.isDerivedProfile),
    [runtimes]
  )
  const derivedProfiles = React.useMemo(
    () => runtimes.filter((r) => r.isDerivedProfile),
    [runtimes]
  )

  const agentCountByAdapter = React.useMemo(() => {
    const map = new Map<string, number>()
    for (const prof of derivedProfiles) {
      const base = prof.baseRuntimeId || ""
      if (base) map.set(base, (map.get(base) ?? 0) + 1)
    }
    return map
  }, [derivedProfiles])

  const handleRescan = async () => {
    if (!service || refreshing) return
    setRefreshing(true)
    try {
      await service.refresh()
    } catch (err) {
      toast.error(
        _t("adapter.toastActionFailed", {
          error: err instanceof Error ? err.message : String(err),
        })
      )
    } finally {
      setRefreshing(false)
    }
  }

  const handleDeleteDerived = async (id: string) => {
    if (!service || deletingId) return
    setDeletingId(id)
    try {
      await service.deleteOverride(id)
      if (editingDerivedId === id) setEditingDerivedId(null)
      toast.success(_t("overview.deletedDerivedToast"))
    } catch (err) {
      toast.error(
        _t("adapter.toastActionFailed", {
          error: err instanceof Error ? err.message : String(err),
        })
      )
    } finally {
      setDeletingId(null)
    }
  }

  return (
    <div className="flex flex-col gap-6">
      <SettingsCard
        title={_t("overview.sectionDerived")}
        meta={derivedProfiles.length > 0 ? String(derivedProfiles.length) : undefined}
      >
        {derivedProfiles.length === 0 ? (
          <SettingsRow className="justify-center py-6 text-body text-muted-foreground">
            {_t("overview.derivedEmpty")}
          </SettingsRow>
        ) : (
          derivedProfiles.map((prof) => {
            const isOpen = editingDerivedId === prof.id
            const trackLabel =
              prof.defaultTrackMode === "official"
                ? _t("composer.officialBadge")
                : prof.defaultTrackMode === "direct"
                  ? _t("composer.directBadge")
                  : _t("composer.gatewayBadge")
            return (
              <div key={prof.id} className="flex flex-col border-b border-border last:border-b-0">
                <div className="flex min-h-12 items-center justify-between gap-3 px-4 py-2">
                  <button
                    type="button"
                    aria-expanded={isOpen}
                    onClick={() => setEditingDerivedId(isOpen ? null : prof.id)}
                    className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                  >
                    <ChevronRightIcon
                      className="vtl-disclosure size-4 shrink-0 text-muted-foreground"
                      data-open={isOpen}
                    />
                    <RuntimeBrandIcon
                      runtimeId={prof.id}
                      baseRuntimeId={prof.baseRuntimeId}
                      iconKey={prof.iconKey}
                      customIconUrl={prof.customIconUrl}
                      className="size-4 shrink-0"
                    />
                    <span className="truncate text-body font-medium text-foreground">
                      {prof.name}
                    </span>
                    <span className="shrink-0 rounded-md bg-foreground/[0.06] px-1.5 font-mono text-micro leading-5 text-muted-foreground">
                      {trackLabel}
                    </span>
                    {prof.baseRuntimeId ? (
                      <span className="shrink-0 rounded-md bg-foreground/[0.04] px-1.5 font-mono text-micro leading-5 text-muted-foreground">
                        {prof.baseRuntimeId}
                      </span>
                    ) : null}
                  </button>

                  <AgentRowMenu
                    deleting={deletingId === prof.id}
                    onDelete={() => void handleDeleteDerived(prof.id)}
                  />
                </div>

                {isOpen ? (
                  <div className="border-t border-border bg-foreground/[0.015] p-4">
                    <AcpCustomAgentEditor runtimeId={prof.id} />
                  </div>
                ) : null}
              </div>
            )
          })
        )}
      </SettingsCard>

      <SettingsCard
        title={_t("overview.sectionAdapters")}
        meta={primaryAdapters.length > 0 ? String(primaryAdapters.length) : undefined}
        action={
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={!service || refreshing}
            onClick={() => void handleRescan()}
          >
            <RefreshCwIcon className={cn(refreshing && "animate-spin")} />
            {_t("overview.rescan")}
          </Button>
        }
      >
        {loadError ? (
          <SettingsRow className="bg-destructive/10 text-label text-destructive">
            <div className="flex min-w-0 items-center gap-2">
              <AlertTriangleIcon className="size-4 shrink-0" />
              <span className="truncate">{loadError}</span>
            </div>
            <Button
              type="button"
              size="xs"
              variant="ghost"
              disabled={refreshing}
              onClick={() => void handleRescan()}
            >
              <RefreshCwIcon className={cn(refreshing && "animate-spin")} />
              {_t("overview.retryLoad")}
            </Button>
          </SettingsRow>
        ) : null}

        {primaryAdapters.length === 0 ? (
          <SettingsRow className="justify-center text-body text-muted-foreground">
            {_t("overview.adaptersEmpty")}
          </SettingsRow>
        ) : (
          primaryAdapters.map((rt) => {
            const count = agentCountByAdapter.get(rt.id) ?? 0
            return (
              <SettingsRow key={rt.id}>
                <div className="flex min-w-0 flex-1 items-center gap-2.5">
                  <RuntimeBrandIcon
                    runtimeId={rt.id}
                    iconKey={rt.iconKey}
                    customIconUrl={rt.customIconUrl}
                    className="size-4 shrink-0"
                  />
                  <span className="shrink-0 text-body font-medium text-foreground">{rt.name}</span>
                  <span className="shrink-0 rounded-md bg-foreground/[0.06] px-1.5 font-mono text-micro leading-5 text-muted-foreground">
                    {_t("overview.agentCountBadge", { count: String(count) })}
                  </span>
                  {rt.resolvedExecutable ? (
                    <span className="min-w-0 truncate font-mono text-label text-muted-foreground">
                      {rt.resolvedExecutable}
                    </span>
                  ) : null}
                </div>

                <div className="flex shrink-0 items-center gap-2.5">
                  <span
                    className={cn(
                      "inline-flex items-center gap-1 text-label",
                      rt.installed ? "text-success-ink" : "text-muted-foreground"
                    )}
                  >
                    {rt.installed ? <CheckCircle2Icon className="size-3.5" /> : null}
                    {rt.installed ? _t("runtime.installed") : _t("runtime.notInstalled")}
                  </span>

                  <Hint label={_t("overview.openAdapterSettings")} side="top">
                    <button
                      type="button"
                      aria-label={_t("overview.openAdapterSettings")}
                      onClick={() =>
                        ctx.emit(
                          SETTINGS_EVENTS.open,
                          SETTINGS_DIALOG_IDS.extensions,
                          `acp-${rt.id}`,
                          service?.nodeId ?? ctx.backend.nodeId
                        )
                      }
                      className="grid size-7 place-items-center rounded-md text-muted-foreground transition-colors hover:bg-foreground/[0.07] hover:text-foreground"
                    >
                      <SettingsIcon className="size-4" />
                    </button>
                  </Hint>
                </div>
              </SettingsRow>
            )
          })
        )}
      </SettingsCard>
    </div>
  )
}
