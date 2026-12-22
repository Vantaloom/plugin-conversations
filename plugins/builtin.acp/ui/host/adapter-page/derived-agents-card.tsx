import * as React from "react"
import { ChevronDownIcon, ChevronRightIcon, PlusIcon } from "lucide-react"
import { useContributions } from "@vantaloom/workbench-kernel"

import { Button } from "@vantaloom/ui/components/button"
import { toast } from "@vantaloom/ui/components/sonner"

import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  type AcpTrackMode,
  type AgentRuntime,
  type AgentRuntimesService,
  RuntimeBrandIcon,
} from "../../modules/acp/api"
import {
  ACP_AGENT_KINDS,
  type AcpAgentKindEntry,
  pickAcpAgentKind,
} from "../../modules/acp/extension-points"
import { NS } from "../i18n"
import { ImportSessionsDialog } from "../import-sessions/import-sessions-dialog"
import { CreateDerivedAgentForm } from "./create-derived-agent-form"
import { AdapterCardShell, AdapterFieldRow } from "./adapter-card"
import { AgentRowMenu } from "./agent-row-menu"

export { DerivedProfileIdentityCard } from "./derived-identity-card"

export function DerivedAgentsCard({
  runtimeId,
  runtime,
  derivedProfiles,
  service,
  defaultTrack,
  trackOptions,
  supportsDirect,
  supportsGateway,
  renderDerivedSettings,
}: {
  runtimeId: string
  runtime: AgentRuntime | undefined
  derivedProfiles: readonly AgentRuntime[]
  service: AgentRuntimesService | undefined
  defaultTrack: AcpTrackMode
  trackOptions: Array<{ value: AcpTrackMode; label: string }>
  supportsDirect: boolean
  supportsGateway: boolean
  renderDerivedSettings?: (profile: AgentRuntime) => React.ReactNode
}) {
  const _t = useT(NS)
  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const isBuiltinBase =
    runtime?.kind === "builtin" ||
    Boolean(pickAcpAgentKind(agentKinds, runtimeId, runtime?.baseRuntimeId)?.isBuiltinEngine)
  const nativeLocked = isBuiltinBase || Boolean(runtime?.nativeToolsLocked)

  const [spinoffOpen, setSpinoffOpen] = React.useState(false)
  const [expandedDerivedId, setExpandedDerivedId] = React.useState<string | null>(null)
  const [deletingId, setDeletingId] = React.useState<string | null>(null)
  // 「导入已有会话」（L45）：导入到哪个智能体；每次打开换一个 key（重新读），关上后留着挂载放完退场动画。
  const canImportSessions = !isBuiltinBase && Boolean(runtime?.supportsSessionImport)
  const [importTarget, setImportTarget] = React.useState<{ id: string; name: string; key: number } | null>(null)
  const [importOpen, setImportOpen] = React.useState(false)

  const handleDeleteDerivedProfile = async (derivedId: string) => {
    if (!service || deletingId) return
    setDeletingId(derivedId)
    try {
      await service.deleteOverride(derivedId)
      if (expandedDerivedId === derivedId) {
        setExpandedDerivedId(null)
      }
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
    <AdapterCardShell
      title={_t("adapter.sectionSpinoff")}
      meta={derivedProfiles.length > 0 ? String(derivedProfiles.length) : undefined}
      action={
        <Button
          type="button"
          variant={derivedProfiles.length === 0 && !spinoffOpen ? "outline" : "ghost"}
          size="xs"
          onClick={() => setSpinoffOpen((v) => !v)}
        >
          {spinoffOpen ? null : <PlusIcon />}
          {spinoffOpen ? _t("adapter.spinoffCollapse") : _t("adapter.spinoffExpand")}
        </Button>
      }
    >
      {derivedProfiles.map((prof) => {
        const badgeLabel =
          prof.defaultTrackMode === "official"
            ? _t("composer.officialBadge")
            : prof.defaultTrackMode === "direct"
              ? _t("composer.directBadge")
              : _t("composer.gatewayBadge")
        const isExpanded = expandedDerivedId === prof.id
        return (
          <React.Fragment key={prof.id}>
            <AdapterFieldRow>
              <button
                type="button"
                onClick={() => setExpandedDerivedId(isExpanded ? null : prof.id)}
                className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
              >
                {isExpanded ? (
                  <ChevronDownIcon className="size-4 shrink-0 text-muted-foreground" />
                ) : (
                  <ChevronRightIcon className="size-4 shrink-0 text-muted-foreground" />
                )}
                <RuntimeBrandIcon
                  runtimeId={prof.id}
                  baseRuntimeId={prof.baseRuntimeId}
                  iconKey={prof.iconKey}
                  customIconUrl={prof.customIconUrl}
                  className="size-4 shrink-0"
                />
                <span className="truncate text-body font-medium text-foreground">{prof.name}</span>
                <span className="shrink-0 rounded-md bg-foreground/[0.06] px-1.5 font-mono text-micro leading-5 text-muted-foreground">
                  {badgeLabel}
                </span>
                {prof.activeLaunchAlias ? (
                  <span className="truncate font-mono text-caption text-muted-foreground">
                    {prof.activeLaunchAlias}
                  </span>
                ) : null}
              </button>

              <div className="flex shrink-0 items-center gap-1">
                {renderDerivedSettings ? (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    onClick={() => setExpandedDerivedId(isExpanded ? null : prof.id)}
                  >
                    {isExpanded ? _t("adapter.spinoffCloseEditBtn") : _t("adapter.spinoffEditBtn")}
                  </Button>
                ) : null}
                <AgentRowMenu
                  deleting={deletingId === prof.id}
                  onDelete={() => void handleDeleteDerivedProfile(prof.id)}
                  onImportSessions={
                    canImportSessions
                      ? () => {
                          setImportTarget((cur) => ({ id: prof.id, name: prof.name, key: (cur?.key ?? 0) + 1 }))
                          setImportOpen(true)
                        }
                      : undefined
                  }
                />
              </div>
            </AdapterFieldRow>

            {isExpanded && renderDerivedSettings ? (
              <div className="border-b border-border bg-foreground/[0.02] p-4 last:border-b-0">
                {renderDerivedSettings(prof)}
              </div>
            ) : null}
          </React.Fragment>
        )
      })}

      {spinoffOpen ? (
        <CreateDerivedAgentForm
          runtimeId={runtimeId}
          runtime={runtime}
          service={service}
          defaultTrack={defaultTrack}
          trackOptions={trackOptions}
          isBuiltinBase={isBuiltinBase}
          nativeLocked={nativeLocked}
          supportsDirect={supportsDirect}
          supportsGateway={supportsGateway}
          onCreated={(slug) => {
            setSpinoffOpen(false)
            setExpandedDerivedId(slug)
          }}
          onCancel={() => setSpinoffOpen(false)}
        />
      ) : derivedProfiles.length === 0 ? (
        <EmptyState compact title={_t("adapter.spinoffEmpty")} />
      ) : null}

      {importTarget ? (
        <ImportSessionsDialog
          key={importTarget.key}
          agent={importTarget}
          open={importOpen}
          onOpenChange={setImportOpen}
        />
      ) : null}
    </AdapterCardShell>
  )
}
