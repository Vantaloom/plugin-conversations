import * as React from "react"
import { CheckCircle2Icon, RefreshCwIcon } from "lucide-react"
import { useContributions, useWorkbench } from "@vantaloom/workbench-kernel"

import { Button } from "@vantaloom/ui/components/button"
import { OptionSelect } from "@vantaloom/ui/components/option-select"
import { toast } from "@vantaloom/ui/components/sonner"
import { Switch } from "@vantaloom/ui/components/switch"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"

import { SETTINGS_DIALOG_IDS, SETTINGS_EVENTS } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { MenuCheckBox } from "@vantaloom/plugin-sdk/shared/menu"
import { RecognizedModelIcon } from "@vantaloom/plugin-sdk/plugins/model-gateway/model-icon"

import type {
  AcpOfficialModel,
  AcpRuntimeOverride,
  AcpTrackMode,
  AgentRuntime,
  AgentRuntimesService,
} from "../../modules/acp/api"
import {
  ACP_AGENT_KINDS,
  type AcpAgentKindEntry,
  pickAcpAgentKind,
} from "../../modules/acp/extension-points"
import { NS } from "../i18n"
import { useAgentDefaultModelIcon } from "../use-agent-default-model-icon"
import { DirectEndpointFields } from "./direct-endpoint-fields"
import { AdapterCardShell, AdapterFieldRow } from "./adapter-card"

export function TrackCredentialsCard({
  runtimeId,
  runtime,
  override,
  service,
  activeTrack,
  trackOptions,
  supportsOfficial,
  supportsDirect,
  supportsGateway,
  directUrl,
  onDirectUrlChange,
  directKey,
  onDirectKeyChange,
  directModels,
  checkedDirectSet,
  savePatch,
}: {
  runtimeId: string
  runtime: AgentRuntime | undefined
  override: AcpRuntimeOverride | undefined
  service: AgentRuntimesService | undefined
  activeTrack: AcpTrackMode
  trackOptions: Array<{ value: AcpTrackMode; label: string }>
  supportsOfficial: boolean
  supportsDirect: boolean
  supportsGateway: boolean
  directUrl: string
  onDirectUrlChange: (val: string) => void
  directKey: string
  onDirectKeyChange: (val: string) => void
  directModels: readonly AcpOfficialModel[]
  checkedDirectSet: ReadonlySet<string>
  savePatch: (patch: AcpRuntimeOverride) => Promise<boolean>
}) {
  const ctx = useWorkbench()
  const _t = useT(NS)
  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const defaultModelIcon = useAgentDefaultModelIcon(runtime?.baseRuntimeId || runtimeId)
  const [copiedDirectKey, setCopiedDirectKey] = React.useState(false)
  const [manualModelInput, setManualModelInput] = React.useState("")
  const pendingSaveRef = React.useRef<Promise<boolean> | null>(null)
  const committedUrlRef = React.useRef<string | null>(null)
  const committedKeyRef = React.useRef<string | null>(null)

  const backendSavedUrl = override?.directBaseUrl ?? runtime?.directBaseUrl ?? ""
  if (committedUrlRef.current !== null && committedUrlRef.current === backendSavedUrl) {
    committedUrlRef.current = null
  }
  if (committedKeyRef.current !== null && directKey.trim() !== committedKeyRef.current) {
    committedKeyRef.current = null
  }

  const latestDirectRef = React.useRef({
    directUrl,
    directKey,
    backendSavedUrl,
    directHeaders: override?.directHeaders,
  })
  latestDirectRef.current = {
    directUrl,
    directKey,
    backendSavedUrl,
    directHeaders: override?.directHeaders,
  }

  const enqueueSavePatch = React.useCallback(
    (patch: AcpRuntimeOverride): Promise<boolean> => {
      const prev = pendingSaveRef.current ?? Promise.resolve(true)
      const next = prev
        .catch(() => false)
        .then(() => savePatch(patch))
      const tracked = next.finally(() => {
        if (pendingSaveRef.current === tracked) {
          pendingSaveRef.current = null
        }
      })
      pendingSaveRef.current = tracked
      return tracked
    },
    [savePatch]
  )

  const activeNodeId = service?.nodeId ?? ctx.backend.nodeId ?? "local"
  const probing = service?.isProbingModels(runtimeId, activeNodeId, activeTrack) ?? false

  const flushPendingDirectCredentials = async (): Promise<boolean> => {
    if (pendingSaveRef.current) {
      const ok = await pendingSaveRef.current
      if (!ok) return false
    }
    const cur = latestDirectRef.current
    const cleanUrl = cur.directUrl.trim()
    const cleanKey = cur.directKey.trim()
    const effectiveSavedUrl = committedUrlRef.current ?? cur.backendSavedUrl
    const needUrl = cleanUrl !== effectiveSavedUrl
    const needKey = cleanKey.length > 0 && cleanKey !== committedKeyRef.current
    if (!needUrl && !needKey) return true
    const patch: AcpRuntimeOverride = { runtimeId }
    if (needUrl) {
      patch.directBaseUrl = cleanUrl
      committedUrlRef.current = cleanUrl
    }
    if (needKey) {
      patch.directApiKey = cleanKey
      committedKeyRef.current = cleanKey
    }
    if (cur.directHeaders) patch.directHeaders = cur.directHeaders
    const ok = await enqueueSavePatch(patch)
    if (ok) {
      if (needKey) {
        committedKeyRef.current = null
        onDirectKeyChange("")
      }
    } else {
      if (needUrl) committedUrlRef.current = null
      if (needKey) committedKeyRef.current = null
    }
    return ok
  }

  const handlePullModels = async (mode: "official" | "direct") => {
    if (!service || probing) return
    try {
      if (mode === "direct") {
        const flushed = await flushPendingDirectCredentials()
        if (!flushed) return
      } else if (pendingSaveRef.current) {
        await pendingSaveRef.current
      }
      const res = await service.probeModels(runtimeId, activeNodeId, mode)
      if (res.warning) {
        toast.info(res.warning)
      } else {
        toast.success(_t("adapter.toastPulledCount", { count: String(res.models.length) }))
      }
    } catch (err) {
      toast.error(
        _t("adapter.toastActionFailed", {
          error: err instanceof Error ? err.message : String(err),
        })
      )
    }
  }

  const officialModels = runtime?.officialModels ?? []
  const officialFilterInit =
    override?.officialModelsFilterInitialized ?? runtime?.officialModelsFilterInitialized ?? false
  const checkedOfficialSet = React.useMemo(() => {
    if (!officialFilterInit) return new Set(officialModels.map((m) => m.id))
    return new Set(override?.enabledOfficialModels ?? runtime?.enabledOfficialModels ?? [])
  }, [
    officialFilterInit,
    officialModels,
    override?.enabledOfficialModels,
    runtime?.enabledOfficialModels,
  ])

  const toggleOfficialModel = (modelId: string) => {
    const next = new Set(checkedOfficialSet)
    if (next.has(modelId)) next.delete(modelId)
    else next.add(modelId)
    void savePatch({
      runtimeId,
      officialModelsFilterInitialized: true,
      enabledOfficialModels: Array.from(next),
    })
  }

  const toggleDirectModel = (modelId: string) => {
    const next = new Set(checkedDirectSet)
    if (next.has(modelId)) next.delete(modelId)
    else next.add(modelId)
    void savePatch({
      runtimeId,
      directModelsFilterInitialized: true,
      enabledDirectModels: Array.from(next),
    })
  }

  const handleAddDirectModels = async () => {
    const tokens = manualModelInput
      .split(/[\n,;\s]+/)
      .map((s) => s.trim())
      .filter(Boolean)
    if (tokens.length === 0) return
    const map = new Map<string, AcpOfficialModel>()
    for (const m of directModels) map.set(m.id, m)
    const nextChecked = new Set(checkedDirectSet)
    for (const tok of tokens) {
      if (!map.has(tok)) {
        map.set(tok, { id: tok, label: tok })
      }
      nextChecked.add(tok)
    }
    const ok = await savePatch({
      runtimeId,
      directModels: Array.from(map.values()),
      directModelsFilterInitialized: true,
      enabledDirectModels: Array.from(nextChecked),
    })
    if (ok) {
      setManualModelInput("")
    }
  }

  const handleRemoveDirectModel = (id: string) => {
    const nextModels = directModels.filter((m) => m.id !== id)
    const nextChecked = new Set(checkedDirectSet)
    nextChecked.delete(id)
    void savePatch({
      runtimeId,
      directModels: nextModels,
      directModelsFilterInitialized: true,
      enabledDirectModels: Array.from(nextChecked),
    })
  }

  const handleCommitDirectApiKey = async () => {
    const val = directKey.trim()
    if (!val || val === committedKeyRef.current) return
    committedKeyRef.current = val
    const ok = await enqueueSavePatch({ runtimeId, directApiKey: val })
    committedKeyRef.current = null
    if (ok) {
      onDirectKeyChange("")
    }
  }

  const handleCopyDirectKey = async () => {
    try {
      const plain =
        directKey.trim() ||
        (runtime?.directHasApiKey && service ? await service.getDirectApiKey(runtimeId) : "")
      if (!plain) return
      const ok = await copyTextToClipboard(plain)
      if (ok) {
        setCopiedDirectKey(true)
        setTimeout(() => setCopiedDirectKey(false), 1500)
      }
    } catch (err) {
      toast.error(
        _t("adapter.toastActionFailed", {
          error: err instanceof Error ? err.message : String(err),
        })
      )
    }
  }

  const isBuiltinBase =
    runtime?.kind === "builtin" ||
    Boolean(
      pickAcpAgentKind(
        agentKinds,
        runtimeId,
        runtime?.baseRuntimeId || override?.baseRuntimeId
      )?.isBuiltinEngine
    )
  const preserveInGateway =
    override?.preserveNativeToolsInGateway ?? runtime?.preserveNativeToolsInGateway ?? true
  const nativeLocked = isBuiltinBase || Boolean(runtime?.nativeToolsLocked)

  return (
    <AdapterCardShell title={_t("adapter.sectionTrack")}>
      <AdapterFieldRow>
        <span className="text-body text-foreground">{_t("adapter.defaultTrackRow")}</span>
        <OptionSelect
          size="sm"
          className="w-64"
          aria-label={_t("adapter.defaultTrackRow")}
          value={activeTrack}
          onValueChange={(val) =>
            void savePatch({ runtimeId, defaultTrackMode: val as AcpTrackMode })
          }
          options={trackOptions}
        />
      </AdapterFieldRow>

      {activeTrack === "official" && supportsOfficial ? (
        <>
          <AdapterFieldRow>
            <span
              className={cn(
                "inline-flex items-center gap-1.5 text-body",
                runtime?.officialSubscriptionDetected
                  ? "text-success-ink"
                  : "text-muted-foreground"
              )}
            >
              {runtime?.officialSubscriptionDetected ? (
                <CheckCircle2Icon className="size-4" />
              ) : null}
              {runtime?.officialSubscriptionDetected
                ? runtime.officialAuthHint
                  ? _t("adapter.subDetected", { hint: runtime.officialAuthHint })
                  : _t("adapter.subDetectedSimple")
                : _t("adapter.subNotDetected")}
            </span>

            <div className="flex items-center gap-1">
              {officialModels.length > 0 ? (
                <>
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    onClick={() =>
                      void savePatch({
                        runtimeId,
                        officialModelsFilterInitialized: true,
                        enabledOfficialModels: officialModels.map((m) => m.id),
                      })
                    }
                  >
                    {_t("adapter.checkAll")}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    onClick={() =>
                      void savePatch({
                        runtimeId,
                        officialModelsFilterInitialized: true,
                        enabledOfficialModels: [],
                      })
                    }
                  >
                    {_t("adapter.uncheckAll")}
                  </Button>
                </>
              ) : null}
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={!runtime?.installed || probing}
                onClick={() => void handlePullModels("official")}
              >
                <RefreshCwIcon className={cn(probing && "animate-spin")} />
                {probing ? _t("adapter.pullingModels") : _t("adapter.pullModels")}
              </Button>
            </div>
          </AdapterFieldRow>

          {officialModels.length === 0 ? (
            <AdapterFieldRow className="justify-center text-body text-muted-foreground">
              {_t("adapter.noOfficialModels")}
            </AdapterFieldRow>
          ) : (
            <div className="flex max-h-64 flex-col overflow-y-auto p-1.5">
              {officialModels.map((model) => {
                const checked = checkedOfficialSet.has(model.id)
                return (
                  <button
                    key={model.id}
                    type="button"
                    onClick={() => toggleOfficialModel(model.id)}
                    className="flex h-8 items-center justify-between gap-3 rounded-lg px-3 text-left text-body transition-colors hover:bg-muted/60"
                  >
                    <span className="flex min-w-0 flex-1 items-center gap-2 text-foreground">
                      <RecognizedModelIcon
                        modelId={model.id}
                        defaultModelIcon={defaultModelIcon}
                        className="size-3.5"
                      />
                      <span className="truncate">{model.label || model.id}</span>
                    </span>
                    <span className="max-w-56 truncate font-mono text-label text-muted-foreground">
                      {model.id}
                    </span>
                    <MenuCheckBox checked={checked} />
                  </button>
                )
              })}
            </div>
          )}
        </>
      ) : null}

      {activeTrack === "direct" && supportsDirect ? (
        <DirectEndpointFields
          directProtocol={pickAcpAgentKind(agentKinds, runtimeId, runtime?.baseRuntimeId || override?.baseRuntimeId)?.directProtocol}
          runtime={runtime}
          directUrl={directUrl}
          onDirectUrlChange={onDirectUrlChange}
          onDirectUrlBlur={() => {
            const nextUrl = directUrl.trim()
            const prev = committedUrlRef.current ?? latestDirectRef.current.backendSavedUrl
            if (nextUrl !== prev) {
              committedUrlRef.current = nextUrl
              void enqueueSavePatch({ runtimeId, directBaseUrl: nextUrl }).then((ok) => {
                if (!ok) {
                  committedUrlRef.current = null
                }
              })
            }
          }}
          directKey={directKey}
          onDirectKeyChange={onDirectKeyChange}
          onCommitDirectApiKey={() => void handleCommitDirectApiKey()}
          copiedDirectKey={copiedDirectKey}
          onCopyDirectKey={() => void handleCopyDirectKey()}
          manualModelInput={manualModelInput}
          onManualModelInputChange={setManualModelInput}
          onAddDirectModels={() => void handleAddDirectModels()}
          probing={probing}
          onPullModels={() => void handlePullModels("direct")}
          directModels={directModels}
          checkedDirectSet={checkedDirectSet}
          onToggleDirectModel={toggleDirectModel}
          onRemoveDirectModel={handleRemoveDirectModel}
          defaultModelIcon={defaultModelIcon}
        />
      ) : null}

      {activeTrack === "custom" && supportsGateway ? (
        <>
          {!nativeLocked ? (
            <AdapterFieldRow>
              <span className="text-body text-foreground">
                {_t("adapter.gatewayPreserveTitle")}
              </span>
              <Switch
                checked={preserveInGateway}
                onCheckedChange={(checked) =>
                  void savePatch({ runtimeId, preserveNativeToolsInGateway: checked })
                }
              />
            </AdapterFieldRow>
          ) : null}
          <AdapterFieldRow>
            <span className="text-body text-foreground">
              {_t("adapter.globalChannelsRow")}
            </span>
            <Button
              type="button"
              variant="outline"
              size="xs"
              onClick={() =>
                ctx.emit(
                  SETTINGS_EVENTS.open,
                  SETTINGS_DIALOG_IDS.extensions,
                  "model-gateway",
                  activeNodeId
                )
              }
            >
              {_t("adapter.openGlobalModelChannels")}
            </Button>
          </AdapterFieldRow>
        </>
      ) : null}
    </AdapterCardShell>
  )
}
