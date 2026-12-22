// 审批设置页（「定制与扩展」里，也可以钉到「设置」）：倒计时到点怎么办（一直等 / 放行 / 拒绝 + 秒数）、
// 审批模式下直接放行的命令白名单（增删即存）。

import * as React from "react"
import { Loader2Icon, PlusIcon, TimerIcon, ListChecksIcon, XIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { Input } from "@vantaloom/ui/components/input"
import { toast } from "@vantaloom/ui/components/sonner"
import { cn } from "@vantaloom/ui/lib/utils"
import { useWorkbench } from "@vantaloom/workbench-kernel"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  ApprovalSettingsClient,
  type ApprovalSettingsView,
  type ApprovalTimeoutMode,
} from "./approval-settings-client"
import { NS } from "./i18n"

const MODES: ApprovalTimeoutMode[] = ["wait", "approve", "reject"]

function Section({ icon, title, aside, children }: { icon: React.ReactNode; title: string; aside?: React.ReactNode; children: React.ReactNode }) {
  return (
    <section className="overflow-hidden rounded-xl border border-border">
      <div className="flex h-11 items-center justify-between gap-3 border-b border-border px-4">
        <h3 className="flex items-center gap-2 text-body font-semibold text-foreground [&_svg]:size-4 [&_svg]:text-muted-foreground">
          {icon}
          {title}
        </h3>
        {aside}
      </div>
      <div className="flex flex-col">{children}</div>
    </section>
  )
}

export function ApprovalSettingsPage({ client: _rootClient }: { client?: ApprovalSettingsClient }) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const client = React.useMemo(() => new ApprovalSettingsClient(ctx), [ctx])
  const [settings, setSettings] = React.useState<ApprovalSettingsView | null>(null)
  const [error, setError] = React.useState<string | null>(null)
  const [draft, setDraft] = React.useState("")
  const [secondsDraft, setSecondsDraft] = React.useState("")

  React.useEffect(() => {
    let disposed = false
    client
      .load()
      .then((s) => {
        if (disposed) return
        setSettings(s)
        setSecondsDraft(String(s.timeoutSeconds || 60))
      })
      .catch((err: unknown) => !disposed && setError(err instanceof Error ? err.message : String(err)))
    return () => {
      disposed = true
    }
  }, [client])

  const save = (next: ApprovalSettingsView) => {
    const prev = settings
    setSettings(next)
    client
      .save(next)
      .then(setSettings)
      .catch((err: unknown) => {
        setSettings(prev)
        toast.error(err instanceof Error ? err.message : String(err))
      })
  }

  if (error) return <p className="px-1 text-body text-destructive">{error}</p>
  if (!settings) {
    return (
      <div className="flex items-center gap-2 px-1 text-body text-muted-foreground">
        <Loader2Icon className="size-4 animate-spin" />
        {_t("settings.loading")}
      </div>
    )
  }

  const commitSeconds = () => {
    const n = Math.round(Number(secondsDraft))
    if (!Number.isFinite(n) || n < 5 || n > 3600) {
      toast.error(_t("settings.secondsRange"))
      setSecondsDraft(String(settings.timeoutSeconds || 60))
      return
    }
    if (n !== settings.timeoutSeconds) save({ ...settings, timeoutSeconds: n })
  }

  const addEntry = () => {
    const entry = draft.trim().replace(/\s+/g, " ")
    if (!entry) return
    setDraft("")
    if (settings.allowlist.includes(entry)) return
    save({ ...settings, allowlist: [...settings.allowlist, entry] })
  }

  return (
    <div className="flex flex-col gap-6">
      <Section icon={<TimerIcon />} title={_t("settings.countdown")}>
        <div className="flex min-h-14 flex-wrap items-center justify-between gap-3 px-4 py-2.5">
          <span className="text-body text-foreground">{_t("settings.onTimeout")}</span>
          <div className="flex items-center gap-2">
            <div className="inline-flex items-center rounded-lg border border-border bg-muted/50 p-0.5">
              {MODES.map((mode) => (
                <button
                  key={mode}
                  type="button"
                  aria-pressed={settings.timeoutMode === mode}
                  onClick={() =>
                    save({
                      ...settings,
                      timeoutMode: mode,
                      timeoutSeconds: mode === "wait" ? settings.timeoutSeconds : settings.timeoutSeconds || Number(secondsDraft) || 60,
                    })
                  }
                  className={cn(
                    "h-7 rounded-md px-3 text-label transition-colors duration-150",
                    settings.timeoutMode === mode ? "bg-background text-foreground shadow-xs" : "text-muted-foreground hover:text-foreground"
                  )}
                >
                  {_t(`settings.mode.${mode}`)}
                </button>
              ))}
            </div>
            {settings.timeoutMode !== "wait" ? (
              <div className="flex items-center gap-1.5">
                <Input
                  type="number"
                  min={5}
                  max={3600}
                  value={secondsDraft}
                  onChange={(e) => setSecondsDraft(e.target.value)}
                  onBlur={commitSeconds}
                  onKeyDown={(e) => e.key === "Enter" && commitSeconds()}
                  aria-label={_t("settings.seconds")}
                  className="h-8 w-20 text-right tabular-nums"
                />
                <span className="text-label text-muted-foreground">{_t("settings.secondsUnit")}</span>
              </div>
            ) : null}
          </div>
        </div>
      </Section>

      <Section
        icon={<ListChecksIcon />}
        title={_t("settings.allowlist")}
        aside={<span className="text-label tabular-nums text-muted-foreground">{settings.allowlist.length}</span>}
      >
        <ul className="max-h-80 overflow-y-auto">
          {settings.allowlist.map((entry) => (
            <li key={entry} className="group/entry flex h-9 items-center gap-2 border-b border-border/60 px-4 last:border-b-0">
              <code className="min-w-0 flex-1 truncate font-mono text-label text-foreground/90">{entry}</code>
              <Hint label={_t("settings.remove")} side="top">
                <Button
                  type="button"
                  size="icon-xs"
                  variant="ghost"
                  aria-label={_t("settings.remove")}
                  onClick={() => save({ ...settings, allowlist: settings.allowlist.filter((e) => e !== entry) })}
                >
                  <XIcon />
                </Button>
              </Hint>
            </li>
          ))}
        </ul>
        <div className="flex items-center gap-2 border-t border-border px-4 py-2.5">
          <Input
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                e.preventDefault()
                addEntry()
              }
            }}
            placeholder={_t("settings.allowlistPlaceholder")}
            aria-label={_t("settings.allowlistAdd")}
            className="h-8 min-w-0 flex-1 font-mono text-label"
          />
          <Button type="button" size="sm" variant="outline" onClick={addEntry} disabled={!draft.trim()}>
            <PlusIcon />
            {_t("settings.allowlistAdd")}
          </Button>
        </div>
      </Section>
    </div>
  )
}
