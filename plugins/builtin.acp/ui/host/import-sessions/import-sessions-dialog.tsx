// 「导入已有会话」（L45）的选择弹窗：从自定义智能体那一行的「…」菜单打开，读这个智能体本机已有的会话（按文件夹分组、
// 可搜、分页），勾选后逐个导入成这个智能体的 Vantaloom 会话。导入一个就打开它；导入多个关掉弹窗并提示结果。
// 导入中不能关弹窗，「停止」= 做完手上这个就停。左下角的会话库位置点了可以换目录（L54）：用工作台的选择文件夹弹窗，
// 选好的目录存成这个智能体的「会话库位置」，列出与导入都读它。

import * as React from "react"
import { FolderIcon, ImportIcon, Loader2Icon } from "lucide-react"
import { useWorkbench } from "@vantaloom/workbench-kernel"

import { Button } from "@vantaloom/ui/components/button"
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@vantaloom/ui/components/dialog"
import { toast } from "@vantaloom/ui/components/sonner"
import { useFilePicker } from "@vantaloom/plugin-sdk/shared/file-picker"
import { SETTINGS_EVENTS } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { ChunkedRows } from "@vantaloom/plugin-sdk/shared/chunked-rows"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { MenuCheckBox } from "@vantaloom/plugin-sdk/shared/menu"
import { useAcpRuntimeOverrides, useAgentRuntimes, type AgentRuntime } from "../../modules/acp/api"
import { importExternalSession, listExternalSessions, scanExternalSessionsStream, type ImportedSession } from "./external-sessions-client"
import { NS } from "./i18n"
import { ImportSessionListRow, ImportSessionsToolbar } from "./import-range-bar"
import {
  appendPage, canSelectSessionRow, type ExternalSessionRow, groupSelection, groupSessionsByFolder,
  type ImportRangePreset, resolveImportRange, type SessionGroup, sessionRowKey, toggleGroup,
} from "./session-groups"

const SEARCH_DEBOUNCE_MS = 250

type ListItem = { type: "group"; group: SessionGroup } | { type: "row"; row: ExternalSessionRow }

interface ListState {
  status: "loading" | "ready" | "error"
  rows: ExternalSessionRow[]
  total: number
  storeDirs: string[]
  error?: string
  loadingMore: boolean
}

const INITIAL_LIST: ListState = { status: "loading", rows: [], total: 0, storeDirs: [], loadingMore: false }

/** RPC 错误给人看的那句（不带 `[internal]` 这类前缀）。 */
function errorText(err: unknown): string {
  const raw =
    err && typeof err === "object" && typeof (err as { rawMessage?: unknown }).rawMessage === "string"
      ? (err as { rawMessage: string }).rawMessage
      : err instanceof Error
        ? err.message
        : String(err)
  return raw.replace(/^\[[a-z_]+\]\s*/, "")
}

export function ImportSessionsDialog({
  agent,
  open,
  onOpenChange,
}: {
  agent: Pick<AgentRuntime, "id" | "name">
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const runtimes = useAgentRuntimes()
  const picker = useFilePicker()
  const savedStoreDir = useAcpRuntimeOverrides().find((o) => o.runtimeId === agent.id)?.sessionStoreDir

  // 智能体列表每次刷新都是新对象：只在智能体本身换了时重读。
  const agentKey = agent.id
  const [query, setQuery] = React.useState("")
  const [debouncedQuery, setDebouncedQuery] = React.useState("")
  const [rangePreset, setRangePreset] = React.useState<ImportRangePreset>("all")
  const [customRounds, setCustomRounds] = React.useState("30")
  const [list, setList] = React.useState<ListState>(INITIAL_LIST)
  const [selected, setSelected] = React.useState<Set<string>>(() => new Set())
  const [importProject, setImportProject] = React.useState(true)
  const [scanProg, setScanProg] = React.useState<{ scanned: number; total: number; label: string } | null>(null)
  const [progress, setProgress] = React.useState<{ done: number; total: number } | null>(null)
  const stopRef = React.useRef(false)
  const loadSeq = React.useRef(0)
  const importing = progress !== null
  const range = React.useMemo(() => resolveImportRange(rangePreset, customRounds), [rangePreset, customRounds])

  React.useEffect(() => {
    const timer = window.setTimeout(() => setDebouncedQuery(query), SEARCH_DEBOUNCE_MS)
    return () => window.clearTimeout(timer)
  }, [query])

  const load = React.useCallback(
    async (offset: number, signal?: AbortSignal) => {
      if (!agentKey) return
      const seq = ++loadSeq.current
      setList((cur) => (offset === 0 ? { ...INITIAL_LIST, storeDirs: cur.storeDirs } : { ...cur, loadingMore: true }))
      if (offset === 0) setScanProg({ scanned: 0, total: 0, label: "" })
      try {
        const page =
          offset === 0
            ? await scanExternalSessionsStream(
                ctx,
                { runtimeId: agentKey, query: debouncedQuery, customStoreDir: savedStoreDir },
                (p) => {
                  if (seq === loadSeq.current) setScanProg(p)
                },
                signal
              ).catch(() => listExternalSessions(ctx, { runtimeId: agentKey, query: debouncedQuery, offset: 0 }, signal))
            : await listExternalSessions(ctx, { runtimeId: agentKey, query: debouncedQuery, offset }, signal)
        if (seq !== loadSeq.current) return
        setScanProg(null)
        setList((cur) => ({
          status: "ready",
          rows: offset === 0 ? page.rows : appendPage(cur.rows, page.rows),
          total: page.total,
          storeDirs: page.storeDirs,
          loadingMore: false,
        }))
      } catch (err) {
        if (seq !== loadSeq.current || signal?.aborted) return
        setScanProg(null)
        setList((cur) =>
          offset === 0
            ? { ...INITIAL_LIST, status: "error", error: errorText(err), storeDirs: cur.storeDirs }
            : { ...cur, loadingMore: false }
        )
        if (offset > 0) toast.error(errorText(err))
      }
    },
    [agentKey, ctx, debouncedQuery, savedStoreDir]
  )

  React.useEffect(() => {
    if (!open) return
    const ac = new AbortController()
    setSelected(new Set())
    void load(0, ac.signal)
    return () => ac.abort()
  }, [load, open])

  const groups = React.useMemo(() => groupSessionsByFolder(list.rows), [list.rows])
  const items = React.useMemo<ListItem[]>(() => {
    const out: ListItem[] = []
    for (const group of groups) {
      out.push({ type: "group", group })
      for (const row of group.rows) out.push({ type: "row", row })
    }
    return out
  }, [groups])
  const rowsInOrder = React.useMemo(() => groups.flatMap((g) => g.rows), [groups])

  const toggleRow = (row: ExternalSessionRow) => {
    if (importing || !canSelectSessionRow(row, range.lastNRounds)) return
    const key = sessionRowKey(row)
    setSelected((cur) => {
      const next = new Set(cur)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }

  const openConversation = (conversationId: string, trackMode?: "official" | "direct" | "custom") => {
    if (trackMode) runtimes?.setConversationTrackMode(conversationId, trackMode)
    onOpenChange(false)
    ctx.emit(SETTINGS_EVENTS.close)
    ctx.shell.navigate(`/conversations/${conversationId}`)
  }

  const runImport = async () => {
    if (importing || !range.valid) return
    const picked = rowsInOrder.filter(
      (row) => selected.has(sessionRowKey(row)) && canSelectSessionRow(row, range.lastNRounds)
    )
    if (picked.length === 0) return
    stopRef.current = false
    setProgress({ done: 0, total: picked.length })
    const imported: Array<{ row: ExternalSessionRow; res: ImportedSession }> = []
    const failures: Array<{ title: string; error: string }> = []
    let single: ImportedSession | null = null
    for (const [i, row] of picked.entries()) {
      if (stopRef.current) break
      try {
        const res = await importExternalSession(ctx, { id: agent.id, name: agent.name }, row, {
          lastNRounds: range.lastNRounds,
          reimport: Boolean(row.importedConversationId && row.partialImport),
          importAssociatedProject: importProject && Boolean(row.legacyProjectId),
        })
        imported.push({ row, res })
        single = res
      } catch (err) {
        failures.push({ title: row.title || row.sessionId, error: errorText(err) })
      }
      setProgress({ done: i + 1, total: picked.length })
    }
    setProgress(null)
    const importedByKey = new Map(imported.map((it) => [sessionRowKey(it.row), it.res]))
    setList((cur) => ({
      ...cur,
      rows: cur.rows.map((row) => {
        const hit = importedByKey.get(sessionRowKey(row))
        if (!hit) return row
        return {
          ...row,
          importedConversationId: hit.conversationId,
          importedRounds: hit.importedRounds || row.importedRounds,
          totalSourceRounds: hit.totalSourceRounds || row.totalSourceRounds,
          partialImport: hit.partialImport,
        }
      }),
    }))
    setSelected((cur) => new Set([...cur].filter((key) => !importedByKey.has(key))))

    for (const failure of failures.slice(0, 3)) toast.error(_t("toast.failed", failure))
    if (failures.length > 3) toast.error(_t("toast.someFailed", { failed: String(failures.length) }))
    if (imported.some((it) => it.res.previousConversationPreserved)) {
      toast(_t("toast.preservedPrevious"))
    }
    if (imported.length === 0) return
    if (picked.length === 1 && single) {
      if (single.cwd && !single.cwdBound) toast(_t("toast.folderNotBound"))
      openConversation(single.conversationId, single.trackMode)
      return
    }
    toast.success(_t("toast.imported", { count: String(imported.length) }))
    onOpenChange(false)
  }

  const now = new Date()
  const todayLabel = (time: string) => _t("time.today", { time })
  const selectedCount = rowsInOrder.filter(
    (row) => selected.has(sessionRowKey(row)) && canSelectSessionRow(row, range.lastNRounds)
  ).length
  // 读失败（多半是选的目录不在了）时显示存下的那个目录，还能点它去换。
  const shownStoreDirs = list.status === "error" && savedStoreDir ? [savedStoreDir] : list.storeDirs
  const storeDirsText = shownStoreDirs.join("\n")

  const chooseStore = async () => {
    if (!picker || !runtimes || importing) return
    const activeNodeId = runtimes.nodeId ?? ctx.backend?.nodeId ?? "local"
    const picked = await picker.open({
      mode: "folder",
      title: _t("dialog.chooseStoreTitle"),
      okLabel: _t("dialog.chooseStoreOk"),
      machine: activeNodeId,
      path: shownStoreDirs[0],
    })
    const dir = picked?.paths[0]
    if (!picked || !dir) return
    const normalize = (id?: string | null) =>
      ctx.backend?.normalizeNodeId ? ctx.backend.normalizeNodeId(id) : (id ?? "").trim() || "local"
    if (normalize(picked.machine) !== normalize(activeNodeId)) {
      toast.error(_t("toast.localOnly"))
      return
    }
    try {
      await runtimes.upsertOverride({ runtimeId: agent.id, sessionStoreDir: dir }, activeNodeId)
    } catch (err) {
      toast.error(errorText(err))
      return
    }
    setSelected(new Set())
    void load(0)
  }

  const renderItem = (item: ListItem) => {
    if (item.type === "group") {
      const { group } = item
      const state = groupSelection(group, selected, range.lastNRounds)
      const selectable = group.rows.some((row) => canSelectSessionRow(row, range.lastNRounds))
      const folderLabel = group.key ? group.name : _t("dialog.noFolder")
      return (
        <div
          key={`g:${group.key}`}
          className="flex h-8 items-center gap-2 px-2.5 pt-1 text-label text-muted-foreground"
        >
          <button
            type="button"
            role="checkbox"
            aria-checked={state === "all" ? true : state === "some" ? "mixed" : false}
            aria-label={_t("dialog.selectGroup", { folder: folderLabel })}
            disabled={!selectable || importing}
            onClick={() => setSelected((cur) => toggleGroup(group, cur, range.lastNRounds))}
            className="grid size-5 shrink-0 place-items-center rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring/40 disabled:opacity-35"
          >
            <MenuCheckBox checked={state === "all"} />
          </button>
          <FolderIcon className="size-3.5 shrink-0" />
          <span className="shrink-0 font-medium text-foreground">{folderLabel}</span>
          {group.key ? (
            <Hint label={group.cwd} side="top">
              <span className="min-w-0 truncate font-mono text-caption">{group.cwd}</span>
            </Hint>
          ) : (
            <span className="min-w-0 flex-1" />
          )}
          {group.cwdMissing ? (
            <span className="shrink-0 rounded-sm bg-warning/10 px-1.5 text-caption leading-5 text-warning-ink">
              {_t("dialog.folderMissing")}
            </span>
          ) : null}
          <span className="ml-auto shrink-0 tabular-nums">{group.rows.length}</span>
        </div>
      )
    }
    const { row } = item
    const key = sessionRowKey(row)
    const rowSelectable = canSelectSessionRow(row, range.lastNRounds)
    return (
      <ImportSessionListRow
        key={`r:${key}`}
        row={row}
        rowKey={key}
        selectable={rowSelectable}
        checked={rowSelectable && selected.has(key)}
        importing={importing}
        now={now}
        todayLabel={todayLabel}
        onToggle={toggleRow}
        onOpenConversation={(id) => openConversation(id)}
      />
    )
  }

  let body: React.ReactNode
  if (list.status === "loading") {
    const pct = scanProg && scanProg.total > 0 ? Math.min(100, Math.round((scanProg.scanned / scanProg.total) * 100)) : 0
    body = (
      <div className="flex h-full flex-col items-center justify-center gap-3 px-12 text-body text-muted-foreground">
        <div className="flex items-center gap-2">
          <Loader2Icon className="size-4 animate-spin" />
          <span>
            {scanProg && scanProg.total > 0
              ? _t("dialog.scanning", { scanned: String(scanProg.scanned), total: String(scanProg.total) })
              : _t("dialog.loading")}
          </span>
        </div>
        {scanProg && scanProg.total > 0 ? (
          <div className="h-1.5 w-64 overflow-hidden rounded-full bg-foreground/[0.08]">
            <div className="h-full rounded-full bg-foreground transition-[width] duration-150" style={{ width: `${pct}%` }} />
          </div>
        ) : null}
      </div>
    )
  } else if (list.status === "error") {
    body = (
      <EmptyState
        compact
        description={list.error}
        action={
          <Button type="button" variant="outline" size="sm" onClick={() => void load(0)}>
            {_t("dialog.retry")}
          </Button>
        }
        className="h-full"
      />
    )
  } else if (list.rows.length === 0) {
    body = (
      <EmptyState
        compact
        description={debouncedQuery.trim() ? _t("dialog.noMatch") : _t("dialog.empty")}
        className="h-full"
      />
    )
  } else {
    body = (
      <>
        <ChunkedRows
          items={items}
          render={renderItem}
          rowEstimate={32}
          className="flex flex-col"
        />
        {list.rows.length < list.total ? (
          <div className="flex justify-center py-2">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              disabled={list.loadingMore || importing}
              onClick={() => void load(list.rows.length)}
            >
              {list.loadingMore ? <Loader2Icon className="animate-spin" /> : null}
              {_t("dialog.loadMore")}
            </Button>
          </div>
        ) : null}
      </>
    )
  }

  const title = _t("dialog.title", { agent: agent.name })
  return (
    <Dialog open={open} onOpenChange={(next) => (!importing || next) && onOpenChange(next)}>
      <DialogContent
        hideClose={importing}
        aria-describedby={undefined}
        onEscapeKeyDown={(event) => {
          if (importing) event.preventDefault()
        }}
        onInteractOutside={(event) => {
          if (importing) event.preventDefault()
        }}
        className="h-[min(40rem,calc(100svh-4rem))] max-w-3xl"
      >
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
        </DialogHeader>

        <ImportSessionsToolbar
          query={query}
          onQueryChange={setQuery}
          rangePreset={rangePreset}
          onRangePresetChange={setRangePreset}
          customRounds={customRounds}
          onCustomRoundsChange={setCustomRounds}
          disabled={importing}
        />

        <DialogBody role="listbox" aria-multiselectable aria-label={title} className="gap-0 px-3 py-2">
          {body}
        </DialogBody>

        <DialogFooter className="gap-3">
          {picker && runtimes ? (
            <Hint label={[storeDirsText, _t("dialog.changeStore")].filter(Boolean).join("\n")} side="top">
              <button
                type="button"
                disabled={importing}
                onClick={() => void chooseStore()}
                className="min-w-0 flex-1 truncate rounded-md text-left font-mono text-caption text-muted-foreground outline-none transition-colors contain-inline-size hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/40 disabled:pointer-events-none"
              >
                {shownStoreDirs.join(" · ") || _t("dialog.changeStore")}
              </button>
            </Hint>
          ) : (
            <Hint label={storeDirsText} side="top">
              <span className="min-w-0 flex-1 truncate font-mono text-caption text-muted-foreground contain-inline-size">
                {shownStoreDirs.join(" · ")}
              </span>
            </Hint>
          )}
          <span className="shrink-0 text-body text-muted-foreground tabular-nums">
            {progress
              ? _t("dialog.progress", { done: String(progress.done), total: String(progress.total) })
              : _t("dialog.selected", { count: String(selectedCount) })}
          </span>
          {rowsInOrder.some((r) => Boolean(r.legacyProjectId)) ? (
            <button
              type="button"
              role="checkbox"
              aria-checked={importProject}
              disabled={importing}
              onClick={() => setImportProject((v) => !v)}
              className="flex shrink-0 items-center gap-1.5 text-label text-foreground outline-none"
            >
              <MenuCheckBox checked={importProject} />
              <span>{_t("dialog.importProject")}</span>
            </button>
          ) : null}
          {importing ? (
            <Button type="button" variant="outline" onClick={() => (stopRef.current = true)}>
              {_t("dialog.stop")}
            </Button>
          ) : (
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              {_t("dialog.cancel")}
            </Button>
          )}
          <Button type="button" disabled={importing || !range.valid || selectedCount === 0} onClick={() => void runImport()}>
            {importing ? <Loader2Icon className="animate-spin" /> : <ImportIcon />}
            {importing ? _t("dialog.importing") : _t("dialog.import")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
