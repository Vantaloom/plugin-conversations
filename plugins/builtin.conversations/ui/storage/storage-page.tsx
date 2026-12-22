// 「存储」设置页（L53）：数据目录总占用，按会话（每个会话名下各插件存的全部东西）、全局分类、没人认领的目录、
// 孤儿（已删会话留下的、用完没删的）列出来；重新扫描在后台跑，扫的时候显示进度；清理孤儿前后端都会再核一遍。
// 总览下面的设置卡片由别的插件经插槽 STORAGE_SLOTS.cards 放进来（临时会话的清理天数，L65）。

import * as React from "react"
import { create } from "@bufbuild/protobuf"
import {
  CommandMetaSchema,
  GetHostEnvironmentRequestSchema,
  type HostEnvironmentSnapshot,
  KernelHostService,
  NodeTargetSchema,
  QosTier,
  SetHostIntegrationRequestSchema,
} from "@vantaloom/contracts"
import { CopyIcon, FolderOpenIcon, InfoIcon, Loader2Icon, RefreshCwIcon, Trash2Icon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { SettingsCard, SettingsRow, SettingsRowLabel } from "@vantaloom/ui/components/settings-card"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { Slot, useWorkbench } from "@vantaloom/workbench-kernel"
import { useConversationList } from "../modules/conversation-data/api"
import "@vantaloom/plugin-sdk/plugins/plugin-market/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { STORAGE_SLOTS } from "../modules/storage/extension-points"
import { MESSAGES, NS } from "./i18n"
import { StorageClient } from "./storage-client"
import { type CategoryPart, formatBytes, type StorageSnapshot, summarize } from "./storage-model"

const SHOWN_CONVERSATIONS = 100

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

export function StoragePage({ client: _rootClient }: { client?: StorageClient }) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const client = React.useMemo(() => new StorageClient(ctx), [ctx])
  const allConversations = useConversationList()
  const activeNode = ctx.backend?.nodeId || "local"
  const [snap, setSnap] = React.useState<StorageSnapshot | null>(null)
  const [hostEnv, setHostEnv] = React.useState<HostEnvironmentSnapshot | null>(null)
  const [error, setError] = React.useState<string | null>(null)
  const [cleaning, setCleaning] = React.useState(false)
  const [pruningCache, setPruningCache] = React.useState(false)

  const refreshHostEnv = React.useCallback(async () => {
    try {
      const hostClient = ctx.backend.transport.client(KernelHostService)
      const res = await hostClient.getHostEnvironment(
        create(GetHostEnvironmentRequestSchema, {
          target: create(NodeTargetSchema, { nodeId: activeNode }),
        })
      )
      if (res.snapshot) setHostEnv(res.snapshot)
    } catch (err) {
      console.warn("[storage] getHostEnvironment failed:", err)
    }
  }, [activeNode, ctx.backend])

  const load = React.useCallback(
    async (rescan: boolean) => {
      try {
        setError(null)
        setSnap(await client.usage(rescan))
      } catch (err) {
        setError(errorText(err))
      }
    },
    [client]
  )

  // 进来先给上次的结果；从没扫过就直接扫一次。
  React.useEffect(() => {
    void refreshHostEnv()
    void (async () => {
      try {
        const first = await client.usage(false)
        setSnap(first)
        if (!first.scannedAt && !first.scanning) setSnap(await client.usage(true))
      } catch (err) {
        setError(errorText(err))
      }
    })()
  }, [client, refreshHostEnv])

  React.useEffect(() => {
    if (!snap?.scanning) return
    const timer = setInterval(() => void load(false), 300)
    return () => clearInterval(timer)
  }, [snap?.scanning, load])

  const liveOnActiveNode = React.useMemo(() => {
    const norm = (id?: string | null) =>
      ctx.backend?.normalizeNodeId ? ctx.backend.normalizeNodeId(id) : (id ?? "").trim() || "local"
    const target = norm(activeNode)
    const map = new Map<string, string>()
    for (const c of allConversations) {
      if (norm(c.machine) === target) {
        map.set(c.id, c.title || c.id)
      }
    }
    return map
  }, [activeNode, allConversations, ctx.backend])

  const summary = React.useMemo(() => {
    const items = (snap?.items ?? []).map((it) =>
      it.orphan && it.conversationId && liveOnActiveNode.has(it.conversationId)
        ? { ...it, orphan: false }
        : it
    )
    return summarize(items)
  }, [liveOnActiveNode, snap])
  // 没人认领的顶层项：空的（0 字节）不列，大的在前。
  const unclaimed = React.useMemo(
    () => (snap?.unclaimed ?? []).filter((u) => u.logical > 0).sort((a, b) => b.logical - a.logical),
    [snap]
  )
  const categoryLabel = (c: string) => {
    const key = `category.${c}`
    return key in MESSAGES.zh ? _t(key) : c
  }
  const titleOf = (id: string) => liveOnActiveNode.get(id) || id
  const partsHint = (parts: CategoryPart[]) => parts.map((p) => `${categoryLabel(p.category)} ${formatBytes(p.logical)}`).join(" · ")
  const done = snap?.providers.filter((p) => p.done).length ?? 0
  const failed = snap?.providers.filter((p) => p.error) ?? []

  const clean = () => {
    setCleaning(true)
    client
      .cleanOrphans()
      .then((r) => {
        toast(_t("clean.done", { count: r.removed, size: formatBytes(r.freedBytes) }))
        for (const f of r.failures) toast.error(_t("clean.partial", { name: f.pluginId || f.capability, error: f.error }))
        void load(true)
      })
      .catch((err: unknown) => toast.error(errorText(err)))
      .finally(() => setCleaning(false))
  }

  const rootPath = hostEnv?.storageRoot || snap?.root || ""
  const oldCacheCount = hostEnv?.cachedOldPluginVersionsCount ?? 0
  const oldCacheBytes = Number(hostEnv?.cachedOldPluginVersionsBytes ?? 0n)

  const openRootFolder = async () => {
    try {
      const hostClient = ctx.backend.transport.client(KernelHostService)
      const res = await hostClient.setHostIntegration(
        create(SetHostIntegrationRequestSchema, {
          meta: create(CommandMetaSchema, {
            commandId: `open-root-${Date.now()}`,
            qos: QosTier.P1_CONTROL,
            targetNodeId: activeNode,
          }),
          openStorageFolder: true,
        })
      )
      if (!res.ok && res.errorMessage) toast.error(res.errorMessage)
    } catch (err) {
      toast.error(errorText(err))
    }
  }

  const prunePluginCache = () => {
    if (!ctx.pluginMarket) return
    setPruningCache(true)
    ctx.pluginMarket
      .pruneCache(0)
      .then((res) => {
        toast.success(_t("root.pruneDone", { count: res.removedVersions, size: formatBytes(res.freedBytes) }))
        void refreshHostEnv()
        void load(true)
      })
      .catch(() => {
        // Error toast already surfaced by pluginMarket service.
      })
      .finally(() => setPruningCache(false))
  }

  return (
    <div className="flex flex-col gap-4">
      <SettingsCard
        title={_t("section.rootLocation")}
        action={
          <div className="flex items-center gap-1.5">
            {rootPath ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => {
                  void copyTextToClipboard(rootPath).then((ok) => {
                    if (ok) toast.success(_t("root.copiedPath"))
                  })
                }}
              >
                <CopyIcon />
                {_t("root.copyPath")}
              </Button>
            ) : null}
            {activeNode === "local" && rootPath ? (
              <Button type="button" size="sm" variant="outline" onClick={() => void openRootFolder()}>
                <FolderOpenIcon />
                {_t("root.openFolder")}
              </Button>
            ) : null}
          </div>
        }
      >
        <SettingsRow className="min-h-11 py-2">
          <div className="flex items-center gap-1.5">
            <SettingsRowLabel>{_t("root.pathLabel")}</SettingsRowLabel>
            <Hint label={_t("root.portableHint")} side="top">
              <span className="inline-flex text-muted-foreground">
                <InfoIcon className="size-3.5" />
              </span>
            </Hint>
          </div>
          <Hint label={rootPath || undefined} side="left">
            <span className="max-w-[62%] truncate font-mono text-label text-muted-foreground">
              {rootPath || _t("state.loading")}
            </span>
          </Hint>
        </SettingsRow>
        <SettingsRow className="min-h-11 py-2">
          <div className="flex min-w-0 flex-col">
            <SettingsRowLabel>{_t("root.pluginCache")}</SettingsRowLabel>
            <span className="text-caption text-muted-foreground">
              {oldCacheCount > 0
                ? _t("root.pluginCacheMeta", { count: oldCacheCount, size: formatBytes(oldCacheBytes) })
                : _t("root.pluginCacheEmpty")}
            </span>
          </div>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={pruningCache || !ctx.pluginMarket || (hostEnv !== null && oldCacheCount === 0)}
            onClick={prunePluginCache}
          >
            {pruningCache ? <Loader2Icon className="animate-spin" /> : <Trash2Icon />}
            {_t("root.pruneCache")}
          </Button>
        </SettingsRow>
      </SettingsCard>

      <SettingsCard
        title={_t("section.usage")}
        action={
          <>
            <Button type="button" size="sm" variant="outline" disabled={!snap || snap.scanning} onClick={() => void load(true)}>
              {snap?.scanning ? <Loader2Icon className="animate-spin" /> : <RefreshCwIcon />}
              {snap?.scanning ? _t("action.scanning", { done, total: snap.providers.length }) : _t("action.rescan")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={cleaning || !snap || snap.scanning || summary.orphans.length === 0}
              onClick={clean}
            >
              {cleaning ? <Loader2Icon className="animate-spin" /> : <Trash2Icon />}
              {cleaning ? _t("action.cleaning") : _t("action.clean", { size: formatBytes(summary.orphanBytes) })}
            </Button>
          </>
        }
      >
        {error ? (
          <SettingsRow>
            <span className="min-w-0 text-label text-destructive">{error}</span>
          </SettingsRow>
        ) : !snap ? (
          <SettingsRow>
            <span className="text-label text-muted-foreground">{_t("state.loading")}</span>
          </SettingsRow>
        ) : (
          <>
            <div className="grid grid-cols-3 gap-2 border-b border-border px-4 py-3 last:border-b-0">
              <Stat
                label={_t("stat.total")}
                value={formatBytes(snap.total)}
                hint={snap.scannedAt ? `${snap.root} · ${_t("stat.onDisk", { size: formatBytes(snap.totalAllocated) })}` : undefined}
              />
              <Stat label={_t("stat.conversations")} value={String(snap.conversationCount)} />
              <Stat label={_t("stat.orphans")} value={formatBytes(summary.orphanBytes)} />
            </div>
            {!snap.scannedAt && !snap.scanning ? (
              <SettingsRow>
                <span className="text-label text-muted-foreground">{_t("state.neverScanned")}</span>
              </SettingsRow>
            ) : null}
            {failed.map((p) => (
              <SettingsRow key={p.capability}>
                <span className="min-w-0 truncate text-label text-destructive">
                  {_t("provider.failed", { name: p.pluginId || p.capability, error: p.error })}
                </span>
              </SettingsRow>
            ))}
          </>
        )}
      </SettingsCard>

      <Slot id={STORAGE_SLOTS.cards} />

      {snap && summary.conversations.length > 0 ? (
        <SettingsCard title={_t("section.conversations")}>
          {summary.conversations.slice(0, SHOWN_CONVERSATIONS).map((c) => (
            <SizeRow key={c.id} label={titleOf(c.id)} size={c.logical} hint={partsHint(c.parts)} />
          ))}
          {summary.conversations.length > SHOWN_CONVERSATIONS ? (
            <SettingsRow>
              <span className="text-label text-muted-foreground">
                {_t("row.more", { count: summary.conversations.length - SHOWN_CONVERSATIONS })}
              </span>
            </SettingsRow>
          ) : null}
        </SettingsCard>
      ) : null}

      {snap && summary.global.length > 0 ? (
        <SettingsCard title={_t("section.global")}>
          {summary.global.map((g) => (
            <SizeRow key={g.category} label={categoryLabel(g.category)} size={g.logical} hint={_t("row.files", { count: g.files })} />
          ))}
        </SettingsCard>
      ) : null}

      {unclaimed.length > 0 ? (
        <SettingsCard title={_t("section.unclaimed")}>
          {unclaimed
            .map((u) => (
              <SizeRow key={u.name} label={u.name} mono size={u.logical} hint={_t("row.files", { count: u.files })} />
            ))}
        </SettingsCard>
      ) : null}

      {snap && summary.orphans.length > 0 ? (
        <SettingsCard title={_t("section.orphans")}>
          {summary.orphans.map((o) => (
            <SizeRow
              key={o.conversationId || "-"}
              label={
                o.conversationId
                  ? _t("row.deletedConversation", { id: o.conversationId })
                  : o.parts.map((p) => categoryLabel(p.category)).join("、")
              }
              size={o.logical}
              hint={partsHint(o.parts)}
            />
          ))}
        </SettingsCard>
      ) : null}
    </div>
  )
}

function SizeRow({ label, size, hint, mono }: { label: string; size: number; hint?: string; mono?: boolean }) {
  return (
    <SettingsRow className="min-h-10 py-1.5">
      <SettingsRowLabel className={mono ? "font-mono text-label" : undefined}>{label}</SettingsRowLabel>
      <Hint label={hint || undefined} side="left">
        <span className="shrink-0 text-label tabular-nums text-muted-foreground">{formatBytes(size)}</span>
      </Hint>
    </SettingsRow>
  )
}

function Stat({ label, value, hint }: { label: string; value: string; hint?: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <span className="text-caption text-muted-foreground">{label}</span>
      <Hint label={hint} side="bottom">
        <span className="w-fit text-body font-medium tabular-nums text-foreground">{value}</span>
      </Hint>
    </div>
  )
}
