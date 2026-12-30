// 新建自定义智能体的主画布（/agents/new/<机器>/<运行时>）：还不是对话，先挑这个运行时能用的预设——
// 像插件市场一样一格一格排在中间（同一套卡片、搜索框、类别），点一张开详情弹窗，弹窗里「应用」才真的开出会话。

import * as React from "react"
import { BadgeCheckIcon, MonitorIcon, UsersIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@vantaloom/ui/components/dialog"
import { useWorkbench } from "@vantaloom/workbench-kernel"

import { resolveInitialConversationPool, RuntimeBrandIcon, useRuntimeName } from "../modules/acp/api"
import { useConversations } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import { useMachines } from "@vantaloom/plugin-sdk/plugins/shell/api"
import { CategoryChips, GalleryCard, GalleryGrid, matchesQuery, PluginGlyph, SearchField } from "@vantaloom/plugin-sdk/shared/gallery"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { TabHeader, TabHeaderTitle } from "@vantaloom/plugin-sdk/shared/tab-header"

import { NS } from "./i18n"
import { type AgentPreset, EMPTY_AGENT_PRESETS, PRESET_CATEGORY_ORDER, type PresetCategory } from "./types"

export const PRESET_ROUTE_PREFIX = "/agents/new/"

/** 挑预设那一页的路由：哪台机器（本机写 local）上的哪个运行时。 */
export function presetRoute(machine: string | undefined, runtime: string): string {
  return `${PRESET_ROUTE_PREFIX}${encodeURIComponent(machine ?? "local")}/${encodeURIComponent(runtime)}`
}

function parseRoute(route: string): { machine: string; runtime: string } {
  const [machine = "local", runtime = ""] = route.slice(PRESET_ROUTE_PREFIX.length).split("/").map(decodeURIComponent)
  return { machine, runtime }
}

function formatUses(uses: number): string {
  return uses >= 1000 ? `${(uses / 1000).toFixed(1)}k` : String(uses)
}

function Author({ preset }: { preset: AgentPreset }) {
  const _t = useT(NS)
  return (
    <div className="flex min-w-0 items-center gap-1 text-label text-muted-foreground">
      <span className="truncate">{preset.author}</span>
      {preset.official ? <BadgeCheckIcon aria-label={_t("author.official")} className="size-3.5 shrink-0 text-info" /> : null}
    </div>
  )
}

/** 顶栏上的小牌子：在哪台机器、哪个运行时。 */
function HeaderChip({ icon, children }: { icon: React.ReactNode; children: React.ReactNode }) {
  return (
    <span className="flex h-6 min-w-0 items-center gap-1.5 rounded-md bg-muted px-2 text-label text-foreground/80 [&>svg]:size-3.5 [&>svg]:shrink-0">
      {icon}
      <span className="truncate">{children}</span>
    </span>
  )
}

export function PresetGalleryPage({ route }: { route: string }) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const conversations = useConversations()
  const target = parseRoute(route)
  const machines = useMachines()
  const normalizedTargetMachine = ctx.backend?.normalizeNodeId
    ? ctx.backend.normalizeNodeId(target.machine)
    : (target.machine || "local")
  const machine =
    machines.find((item) => item.id === target.machine) ??
    (normalizedTargetMachine === "local" ? machines.find((item) => item.isSelf) : undefined)
  const runtimeName = useRuntimeName(target.runtime, machine ? { id: machine.id, os: machine.os } : undefined)
  const [query, setQuery] = React.useState("")
  const [category, setCategory] = React.useState<PresetCategory | "all">("all")
  const [detail, setDetail] = React.useState<AgentPreset | null>(null)

  if (normalizedTargetMachine !== "local" && !machine?.online) {
    return <EmptyState description={_t("machine.unavailable")} />
  }

  const usable = EMPTY_AGENT_PRESETS.filter((preset) => preset.runtimes.includes(target.runtime))
  const matched = [...usable]
    .sort((a, b) => b.uses - a.uses)
    .filter(
      (preset) =>
        (category === "all" || preset.category === category) &&
        matchesQuery(query, preset.name, preset.summary, preset.description, preset.author, _t(`category.${preset.category}`))
    )

  const apply = (preset: AgentPreset) => {
    const targetMachine = machine && !machine.isSelf ? machine.id : undefined
    const pool = resolveInitialConversationPool(
      ctx,
      target.runtime,
      targetMachine ?? machine?.id ?? target.machine
    )
    let record
    try {
      record = conversations.create({
        machine: targetMachine,
        runtime: target.runtime,
        runtimeName,
        preset: preset.name,
        title: preset.name,
        trackMode: pool.trackMode,
        connectionPoolKey: pool.connectionPoolKey,
      })
    } catch {
      return
    }
    setDetail(null)
    ctx.shell.navigate(`/conversations/${record.id}`)
    ctx.shell.record("agents", `应用预设「${preset.name}」-> ${machine?.name ?? "本机"} · ${runtimeName}`)
  }

  return (
    <div className="vtl-view-fade-in flex min-h-0 min-w-0 flex-1 flex-col">
      <TabHeader>
        <TabHeaderTitle>{_t("action.new")}</TabHeaderTitle>
        <HeaderChip icon={<MonitorIcon />}>{machine?.name ?? target.machine}</HeaderChip>
        <HeaderChip icon={<RuntimeBrandIcon runtimeId={target.runtime} />}>{runtimeName}</HeaderChip>
      </TabHeader>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="@container mx-auto flex w-full max-w-5xl flex-col gap-4 px-8 py-6">
          <SearchField value={query} onChange={setQuery} placeholder={_t("search.placeholder")} size="lg" />
          <CategoryChips<PresetCategory | "all">
            label={_t("filter.label")}
            value={category}
            onChange={setCategory}
            options={[
              { value: "all", label: _t("filter.all"), count: usable.length },
              ...PRESET_CATEGORY_ORDER.map((value) => ({
                value,
                label: _t(`category.${value}`),
                count: usable.filter((preset) => preset.category === value).length,
              })).filter((option) => option.count > 0),
            ]}
          />
          {matched.length === 0 ? (
            <div className="rounded-xl border border-dashed border-border">
              <EmptyState
                description={
                  usable.length === 0
                    ? _t("empty.none", { runtime: runtimeName })
                    : _t("empty.noMatch", { query: query.trim() })
                }
              />
            </div>
          ) : (
            <GalleryGrid>
              {matched.map((preset) => (
                <GalleryCard
                  key={preset.id}
                  glyph={<PluginGlyph icon={preset.icon} hue={preset.hue} size="lg" />}
                  title={preset.name}
                  byline={<Author preset={preset} />}
                  summary={preset.summary}
                  onOpen={() => setDetail(preset)}
                  meta={
                    <>
                      <span className="flex items-center gap-1">
                        <UsersIcon aria-hidden className="size-3.5" />
                        {formatUses(preset.uses)}
                      </span>
                      <span>{preset.model}</span>
                      {category === "all" ? <span className="ml-auto">{_t(`category.${preset.category}`)}</span> : null}
                    </>
                  }
                />
              ))}
            </GalleryGrid>
          )}
        </div>
      </div>
      <PresetDialog preset={detail} onClose={() => setDetail(null)} onApply={apply} />
    </div>
  )
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="pt-0.5 text-label text-muted-foreground">{label}</dt>
      <dd className="flex min-w-0 flex-wrap gap-1.5 text-body text-foreground">{children}</dd>
    </>
  )
}

function Tag({ children }: { children: React.ReactNode }) {
  return <span className="rounded-md bg-muted px-1.5 py-0.5 text-label text-foreground/80">{children}</span>
}

const PERMISSION_CLASS: Record<AgentPreset["permission"], string> = {
  approval: "text-foreground",
  auto: "text-warning-ink",
  danger: "text-destructive",
}

/** 预设详情：上面是它是谁，中间是它带着什么开局，下面「应用」开出会话。 */
function PresetDialog({
  preset,
  onClose,
  onApply,
}: {
  preset: AgentPreset | null
  onClose: () => void
  onApply: (preset: AgentPreset) => void
}) {
  const _t = useT(NS)
  // 关的时候内容还要留着淡出：记住最后一个。
  const [shown, setShown] = React.useState(preset)
  if (preset && preset !== shown) setShown(preset)
  const current = preset ?? shown
  return (
    <Dialog open={Boolean(preset)} onOpenChange={(open) => (open ? undefined : onClose())}>
      <DialogContent className="max-w-xl">
        {current ? (
          <>
            <DialogHeader className="flex-row items-center justify-start gap-3">
              <PluginGlyph icon={current.icon} hue={current.hue} size="lg" />
              <div className="min-w-0 flex-1">
                <DialogTitle className="block">{current.name}</DialogTitle>
                <Author preset={current} />
              </div>
            </DialogHeader>
            <DialogBody>
            <DialogDescription className="text-sm text-foreground/80">{current.description}</DialogDescription>
            <dl className="grid grid-cols-[4.5rem_minmax(0,1fr)] gap-x-3 gap-y-2.5 rounded-xl border border-border px-4 py-3">
              <Field label={_t("field.model")}>{current.model}</Field>
              <Field label={_t("field.permission")}>
                <span className={PERMISSION_CLASS[current.permission]}>{_t(`permission.${current.permission}`)}</span>
              </Field>
              <Field label={_t("field.tools")}>
                {current.tools.map((tool) => (
                  <Tag key={tool}>{tool}</Tag>
                ))}
              </Field>
              {current.skills.length ? (
                <Field label={_t("field.skills")}>
                  {current.skills.map((skill) => (
                    <Tag key={skill}>{skill}</Tag>
                  ))}
                </Field>
              ) : null}
              {current.rules.length ? (
                <Field label={_t("field.rules")}>
                  {current.rules.map((rule) => (
                    <Tag key={rule}>{rule}</Tag>
                  ))}
                </Field>
              ) : null}
              <Field label={_t("field.prompt")}>
                <pre className="max-h-32 w-full overflow-y-auto rounded-lg bg-muted px-3 py-2 font-mono text-label whitespace-pre-wrap text-foreground/85">
                  {current.prompt}
                </pre>
              </Field>
            </dl>
            </DialogBody>
            <DialogFooter>
              <Button variant="outline" onClick={onClose}>
                {_t("action.cancel")}
              </Button>
              <Button onClick={() => onApply(current)}>{_t("action.apply")}</Button>
            </DialogFooter>
          </>
        ) : null}
      </DialogContent>
    </Dialog>
  )
}
