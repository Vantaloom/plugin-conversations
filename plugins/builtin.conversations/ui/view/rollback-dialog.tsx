import * as React from "react"
import type { FileRollbackItem, FileRollbackReport, RollbackContextResponse } from "@vantaloom/contracts"
import { Button } from "@vantaloom/ui/components/button"
import { Dialog, DialogContent, DialogTitle } from "@vantaloom/ui/components/dialog"
import { Input } from "@vantaloom/ui/components/input"
import { OptionSelect } from "@vantaloom/ui/components/option-select"
import { Progress } from "@vantaloom/ui/components/progress"
import { toast } from "@vantaloom/ui/components/sonner"
import { Switch } from "@vantaloom/ui/components/switch"
import { useConversations, type RollbackInput } from "../modules/conversation-data/api"
import type { AgentConversationFlowEvent } from "../modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"
import type { RollbackActionContext } from "../modules/conversation/extension-points"

type Selected = { nodeId: string; key: string; include: boolean; overwrite: boolean; delta: number }
const keyOf = (row: FileRollbackItem) => row.nodeId + "/" + row.key
const pct = (n?: number) => n == null ? "—" : Math.round(100 * n) + "%"
const errorText = (e: unknown) => e instanceof Error ? e.message : String(e)

export function RollbackDialog({ conversationId: id, target, close, restoreDraft, removeAutoDraft, hasDraft }: {
  conversationId: string
  target: AgentConversationFlowEvent | null
  close: () => void
  restoreDraft: RollbackActionContext["restoreDraft"]
  hasDraft: () => boolean
  removeAutoDraft: () => void
}) {
  const _t = useT(NS)
  const conversations = useConversations()
  const [result, setResult] = React.useState<RollbackContextResponse>()
  const [status, setStatus] = React.useState<RollbackContextResponse>()
  const [progress, setProgress] = React.useState<FileRollbackReport>()
  const [smart, setSmart] = React.useState(false)
  const [hidden, setHidden] = React.useState(false)
  const [busy, setBusy] = React.useState("")
  const [error, setError] = React.useState("")
  const [query, setQuery] = React.useState("")
  const [sort, setSort] = React.useState("path")
  const [offset, setOffset] = React.useState(0)
  const [selected, setSelected] = React.useState<Record<string, Selected>>({})
  const [collapsed, setCollapsed] = React.useState<Set<string>>(new Set())
  const active = React.useRef<AbortController | null>(null)
  const roundId = target?.id
  const report = result?.report
  const writing = ["smart", "context", "recover", "undo"].includes(busy)
  const interrupted = status?.report?.phase === "interrupted"
  const canUndo = status?.canUndo || interrupted

  const refreshStatus = React.useCallback(async () => {
    try {
      const next = await conversations.rollback(id, { action: "status" })
      setStatus(next)
    } catch {
      setStatus(undefined)
    }
  }, [conversations, id])

  React.useEffect(() => { void refreshStatus() }, [refreshStatus])
  React.useEffect(() => {
    if (!busy) return
    let alive = true
    let pending = false
    const timer = setInterval(async () => {
      if (pending) return
      pending = true
      try {
        const r = await conversations.rollback(id, { action: "progress" })
        if (alive) setProgress(r.report)
      } catch {
        if (alive) setProgress(undefined)
      } finally { pending = false }
    }, 350)
    return () => { alive = false; clearInterval(timer) }
  }, [busy, conversations, id])

  const load = React.useCallback(async (input: RollbackInput) => {
    active.current?.abort()
    const c = new AbortController()
    active.current = c
    setError("")
    setBusy(input.action)
    setProgress(undefined)
    try {
      const next = await conversations.rollback(id, { ...input, roundId, signal: c.signal })
      if (!c.signal.aborted) {
        setResult(next)
        if (input.action !== "page") { setSelected({}); setOffset(0); setCollapsed(new Set()) }
      }
    } catch (e) {
      if (!c.signal.aborted) { setError(errorText(e)); void refreshStatus() }
    } finally {
      if (!c.signal.aborted) setBusy("")
    }
  }, [conversations, id, roundId, refreshStatus])

  React.useEffect(() => {
    if (!roundId) return
    setResult(undefined)
    setHidden(false)
    setSmart(false)
    setQuery("")
    setSort("path")
    void load({ action: "preview" })
    return () => { active.current?.abort() }
  }, [load, roundId])

  const page = (start: number, text: string, order: string) => {
    if (!report) return
    setOffset(start)
    setSort(order)
    void load({ action: "page", query: text, offset: start, sort: order, planDigest: report.planDigest })
  }
  const submit = async (action: "context" | "smart" | "undo" | "recover") => {
    if (busy) return
    const restoring = action === "undo" || action === "recover"
    if (!restoring && hasDraft()) { toast.info(_t("rollback.clearComposerFirst")); return }
    setBusy(action)
    setProgress(undefined)
    setError("")
    try {
      const r = await conversations.rollback(id, {
        action, roundId, planDigest: report?.planDigest, operationId: restoring ? status?.report?.operationId : report?.operationId,
        choices: Object.values(selected).map(({ nodeId, key, include, overwrite }) => ({ nodeId, key, include, overwrite })),
      })
      if (!restoring && target && !hasDraft()) restoreDraft({ text: target.title || "", attachments: target.attachments })
      if (restoring) removeAutoDraft()
      setStatus(r)
      for (const note of r.report?.warnings ?? []) if (!report?.warnings.includes(note)) toast.warning(note)
      toast.success(restoring ? _t("rollback.undone") : _t("rollback.done", { count: String(r.report?.affected ?? 0) }))
      close()
      setResult(undefined)
    } catch (e) {
      setError(errorText(e))
      toast.error(errorText(e))
      await refreshStatus()
    } finally { setBusy(""); setHidden(false) }
  }
  const undo = () => void submit(interrupted ? "recover" : "undo")
  const label = (key: string) => {
    const s = _t("rollback." + key)
    return s === "rollback." + key ? key : s
  }
  const choose = (item: FileRollbackItem, include: boolean) => {
    setSelected((cur) => ({ ...cur, [keyOf(item)]: {
      nodeId: item.nodeId, key: item.key, include, overwrite: include && item.conflict,
      delta: Number(include) - Number(item.selected),
    } }))
  }
  const rows = report?.items ?? []
  const count = (report?.affected ?? 0) + Object.values(selected).reduce((acc, v) => acc + v.delta, 0)
  const dismiss = () => {
    if (writing) { setHidden(true); return }
    active.current?.abort()
    setBusy("")
    close()
  }
  const phase = progress?.phase
  const stage = phase === "ledger" || phase === "inspect" ? label(phase) :
    writing ? label(busy === "undo" || busy === "recover" ? "undoing" : "writing") : label("loading")
  const mask = [...collapsed]
  const pending = !!busy
  return (
    <>
      {!target && canUndo && (
        <div className="flex justify-end px-3">
          <Button size="sm" variant="ghost" disabled={pending} onClick={undo}>
            {pending ? stage : label(interrupted ? "recover" : "undo")}
          </Button>
        </div>
      )}
      {hidden && target && <Button size="sm" variant="ghost" onClick={() => setHidden(false)}>{label("show")}</Button>}
      <Dialog open={!!target && !hidden} onOpenChange={(open) => { if (!open) dismiss() }}>
        <DialogContent aria-describedby={undefined} className="max-h-[85vh] gap-4 overflow-y-auto p-5 sm:max-w-4xl">
          <DialogTitle>{label("title")}</DialogTitle>
          <div className="flex flex-wrap gap-2">
            {[false, true].map((v) => (
              <Button type="button" key={String(v)} size="sm" variant={smart === v ? "default" : "outline"}
                disabled={writing} aria-pressed={smart === v} onClick={() => setSmart(v)}>{label(v ? "smart" : "only")}</Button>
            ))}
          </div>
          {pending && <div role="status" className="grid gap-1 text-label">
            {progress?.total ? _t("rollback.progress", { phase: stage, done: String(progress.done), total: String(progress.total) }) : stage}
            <Progress aria-label={stage} value={Number(progress?.done ?? 0)} max={Number(progress?.total ?? 0)} />
          </div>}
          {error && <div role="alert" className="text-label text-destructive">{error}</div>}
          {result && <div className="text-body">{_t("rollback.impact", { rounds: String(result.droppedRounds), events: String(result.droppedEvents) })}</div>}
          {report?.warnings.map((w, i) => <div key={i} className="text-label text-warning-ink">{w}</div>)}
          {smart && report && <div className="flex flex-col gap-2">
            <div className="text-label text-muted-foreground">{_t("rollback.files", { selected: String(count), excluded: String(report.excluded) })}</div>
            <form className="flex items-center gap-2" onSubmit={(e) => { e.preventDefault(); if (!pending) page(0, query, sort) }}>
              <Input type="search" placeholder={label("filter")} value={query} onChange={(e) => setQuery(e.target.value)} />
              <OptionSelect value={sort} disabled={pending} aria-label={label("state")}
                options={["path","state","score","confidence"].map((key) => ({ value: key, label: label(key) }))}
                onValueChange={(val) => page(0, query, val)} />
            </form>
            <div className="max-h-80 overflow-auto rounded-lg border border-border">
              {!rows.length && <div className="p-3 text-label">{label("noFiles")}</div>}
              {rows.map((it, i) => {
                const k = keyOf(it)
                if (sort === "path" && mask.some((prefix) => (it.nodeId + "/" + it.path.replaceAll("\\", "/")).startsWith(prefix))) return null
                const prefix = it.nodeId + "/" + it.path.replaceAll("\\", "/") + "/"
                const rel = it.root && it.path.startsWith(it.root) ? it.path.slice(it.root.length + 1) : it.path
                const checked = selected[k]?.include ?? it.selected
                return <div key={k} className="border-b border-border p-2 last:border-b-0">
                  {rows[i - 1]?.nodeId !== it.nodeId || rows[i - 1]?.root !== it.root
                    ? <div className="mb-2 break-all text-caption text-muted-foreground">{it.nodeId === "local" ? label("local") : it.nodeId} · {it.root}</div> : null}
                  <div className="flex flex-wrap items-center gap-3 text-label">
                    <label className="flex min-w-0 flex-1 items-center gap-2">
                      <Switch checked={checked} disabled={pending || it.blocked} onCheckedChange={(on) => choose(it, on)} />
                      <span className="break-all font-mono">{rel}</span>
                    </label>
                    {it.directory && sort === "path" && <Button size="sm" variant="ghost" aria-label={rel} onClick={() => {
                      const next = new Set(collapsed)
                      if (next.has(prefix)) next.delete(prefix); else next.add(prefix)
                      setCollapsed(next)
                    }}>{collapsed.has(prefix) ? "▸" : "▾"}</Button>}
                    <span>{label(it.action)}</span>
                    <span className="text-muted-foreground">{label(it.reason)} · {label(it.source)}</span>
                    <span className="tabular-nums">{label("score")} {pct(it.score)} · {label("confidence")} {pct(it.confidence)}</span>
                    <OptionSelect size="sm" aria-label={rel} value={it.preference || "auto"} disabled={pending || it.blocked}
                      options={["auto","keep","ignore"].map((v) => ({ value: v, label: label(v) }))}
                      onValueChange={(preference) => void load({ action: "preference", planDigest: report.planDigest,
                        query, sort, choices: [{ key: it.key, nodeId: it.nodeId, preference }] })} />
                  </div>
                  {it.conflict && <div className="text-label text-warning-ink">{checked ? label("overwrite") : label("external") + " · " + label("skip")}</div>}
                </div>
              })}
            </div>
            {!!result && result.matches > 100 && <div className="flex items-center justify-end gap-2 text-label">
              <Button size="sm" variant="ghost" disabled={pending || offset === 0} onClick={() => page(offset - 100, query, sort)}>{label("previous")}</Button>
              {offset + 1}–{offset + rows.length} / {result.matches}
              <Button size="sm" variant="ghost" disabled={pending || offset + 100 >= result.matches} onClick={() => page(offset + 100, query, sort)}>{label("next")}</Button>
            </div>}
          </div>}
          <div className="flex flex-wrap justify-end gap-2">
            {interrupted && <Button size="sm" disabled={pending} onClick={undo}>{label("recover")}</Button>}
            <Button size="sm" variant="ghost" disabled={pending} onClick={() => void load({ action: "preview", sort, query })}>{label("refresh")}</Button>
            <Button size="sm" variant="outline" onClick={dismiss}>{label(writing ? "background" : "cancel")}</Button>
            <Button size="sm" disabled={pending || !report?.planDigest || !!error || interrupted} onClick={() => void submit(smart ? "smart" : "context")}>{label("apply")}</Button>
          </div>
        </DialogContent>
      </Dialog>
    </>
  )
}
