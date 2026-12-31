import * as React from "react"
import { useWorkbench } from "@vantaloom/workbench-kernel"
import { UploadIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { Input } from "@vantaloom/ui/components/input"
import { OptionSelect } from "@vantaloom/ui/components/option-select"
import { toast } from "@vantaloom/ui/components/sonner"
import { Switch } from "@vantaloom/ui/components/switch"
import { cn } from "@vantaloom/ui/lib/utils"

import { NetworkProxySelect, useNetworkProxySnapshot } from "@vantaloom/plugin-sdk/plugins/network-proxy/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  type AcpTrackMode,
  type AgentRuntime,
  type AgentRuntimesService,
  RuntimeBrandIcon,
  useBrandIconPresetKeys,
} from "../../modules/acp/api"
import { NS } from "../i18n"
import { MAX_ICON_FILE_BYTES } from "./derived-identity-card"
import { AdapterFieldRow } from "./adapter-card"

export function CreateDerivedAgentForm({
  runtimeId,
  runtime,
  service,
  defaultTrack,
  trackOptions,
  isBuiltinBase,
  nativeLocked,
  supportsDirect,
  supportsGateway,
  onCreated,
  onCancel,
}: {
  runtimeId: string
  runtime: AgentRuntime | undefined
  service: AgentRuntimesService | undefined
  defaultTrack: AcpTrackMode
  trackOptions: Array<{ value: AcpTrackMode; label: string }>
  isBuiltinBase: boolean
  nativeLocked: boolean
  supportsDirect: boolean
  supportsGateway: boolean
  onCreated: (slug: string) => void
  onCancel: () => void
}) {
  const _t = useT(NS)
  const proxySnap = useNetworkProxySnapshot()
  const brandIconPresetKeys = useBrandIconPresetKeys()

  const ctx = useWorkbench()
  const manager = ctx.plugins.forNode(service?.nodeId ?? "local")
  const plugins = React.useSyncExternalStore(manager.subscribe, manager.kernelPlugins, manager.kernelPlugins)
  const availability = React.useSyncExternalStore(manager.subscribe, manager.kernelAvailability, manager.kernelAvailability)
  const profiles = supportsDirect && availability === "ready" ? plugins.flatMap((plugin) => {
    if (!plugin.enabled || !plugin.provides.includes("acp.direct." + plugin.id) || plugin.problem || plugin.offNeeds?.length) return []
    return (plugin.contributions ?? []).filter((entry) =>
      entry.point === "acp.direct." + (runtime?.baseRuntimeId || runtimeId) &&
      entry.protocol === 1 && entry.operations.includes("responses") && entry.id.startsWith("https://")
    ).map((entry) => ({
      value: plugin.id,
      label: plugin.id.startsWith("official.") ? entry.label : `${entry.label} · ${plugin.id}`,
      endpoint: entry.id,
    }))
  }) : []
  const [provider, setProvider] = React.useState("")
  const profile = profiles.find((item) => item.value === provider)
  const [spinoffName, setSpinoffName] = React.useState("")
  const [spinoffTrack, setSpinoffTrack] = React.useState<AcpTrackMode>(defaultTrack)
  const [spinoffAlias, setSpinoffAlias] = React.useState("")
  const [spinoffProxyId, setSpinoffProxyId] = React.useState("default")
  const [spinoffPreserveNative, setSpinoffPreserveNative] = React.useState(true)
  const [spinoffDirectUrl, setSpinoffDirectUrl] = React.useState("")
  const [spinoffDirectKey, setSpinoffDirectKey] = React.useState("")
  const [spinoffIconKey, setSpinoffIconKey] = React.useState(runtime?.baseRuntimeId ?? runtimeId)
  const [spinoffCustomIcon, setSpinoffCustomIcon] = React.useState("")
  const [submitting, setSubmitting] = React.useState(false)
  // L49: a second click before the re-render must not create a second agent.
  const submittingRef = React.useRef(false)
  const iconFileRef = React.useRef<HTMLInputElement | null>(null)

  const handleUploadCustomIcon = (event: React.ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0]
    event.target.value = ""
    if (!file) return
    if (file.size > MAX_ICON_FILE_BYTES) {
      toast.error(_t("adapter.spinoffIconTooLarge"))
      return
    }
    const reader = new FileReader()
    reader.onload = () => {
      if (typeof reader.result === "string") {
        setSpinoffCustomIcon(reader.result)
      }
    }
    reader.onerror = () => {
      toast.error(_t("adapter.spinoffIconReadFailed"))
    }
    reader.readAsDataURL(file)
  }

  const handleCreateDerivedProfile = async () => {
    if (!service || !spinoffName.trim() || submittingRef.current || (provider && (!profile || !spinoffDirectKey.trim()))) return
    submittingRef.current = true
    const baseId = runtime?.baseRuntimeId || runtimeId
    const slug = `${baseId}--${Date.now().toString(36)}`
    const cleanName = spinoffName.trim()
    setSubmitting(true)
    try {
      await service.upsertOverride({
        runtimeId: slug,
        baseRuntimeId: baseId,
        displayName: cleanName,
        defaultTrackMode: spinoffTrack,
        launchAlias: isBuiltinBase ? "" : spinoffAlias.trim(),
        proxyId: spinoffProxyId === "default" ? "" : spinoffProxyId,
        preserveNativeToolsInGateway: nativeLocked ? true : spinoffPreserveNative,
        extraEnv: profile ? { VTL_ACP_DIRECT_POLICY: provider } : undefined,
        directBaseUrl: profile?.endpoint ?? (spinoffTrack === "direct" ? spinoffDirectUrl.trim() : ""),
        directApiKey:
          spinoffTrack === "direct" && spinoffDirectKey.trim()
            ? spinoffDirectKey.trim()
            : undefined,
        iconKey: spinoffIconKey,
        customIconUrl: spinoffCustomIcon.trim(),
      })
      if (profile) {
        try {
          const result = await service.probeModels(slug, service.nodeId, "direct")
          if (result.warning) toast.info(result.warning)
        } catch (err) {
          toast.error(err instanceof Error ? err.message : String(err))
        }
      }
      toast.success(_t("adapter.spinoffCreatedToast", { name: cleanName }))
      onCreated(slug)
    } catch (err) {
      toast.error(
        _t("adapter.toastActionFailed", {
          error: err instanceof Error ? err.message : String(err),
        })
      )
    } finally {
      submittingRef.current = false
      setSubmitting(false)
    }
  }

  return (
    <>
      <AdapterFieldRow>
        <span className="text-body text-foreground">{_t("adapter.spinoffNameLabel")}</span>
        <Input
          value={spinoffName}
          onChange={(e) => setSpinoffName(e.target.value)}
          placeholder={_t("adapter.spinoffNamePlaceholder")}
          className="h-8 w-72"
        />
      </AdapterFieldRow>

      <AdapterFieldRow>
        <span className="text-body text-foreground">{_t("adapter.spinoffTrackLabel")}</span>
        <OptionSelect
          size="sm"
          className="w-64"
          aria-label={_t("adapter.spinoffTrackLabel")}
          value={provider || spinoffTrack}
          onValueChange={(val) => {
            const selected = profiles.find((item) => item.value === val)
            setProvider(selected?.value ?? "")
            setSpinoffTrack(selected ? "direct" : val as AcpTrackMode)
            setSpinoffDirectKey("")
            if (selected && !spinoffName.trim()) setSpinoffName(selected.label)
          }}
          options={[...trackOptions, ...profiles]}
        />
      </AdapterFieldRow>

      {!isBuiltinBase && !provider ? (
        <AdapterFieldRow>
          <span className="text-body text-foreground">{_t("adapter.spinoffAliasLabel")}</span>
          <Input
            value={spinoffAlias}
            onChange={(e) => setSpinoffAlias(e.target.value)}
            placeholder={_t("adapter.aliasPlaceholder")}
            className="h-8 w-72 font-mono text-label"
          />
        </AdapterFieldRow>
      ) : null}

      {proxySnap.enabled ? (
        <AdapterFieldRow>
          <span className="text-body text-foreground">{_t("adapter.sectionProxy")}</span>
          <NetworkProxySelect
            value={spinoffProxyId}
            ariaLabel={_t("adapter.sectionProxy")}
            onChange={setSpinoffProxyId}
            className="w-64"
          />
        </AdapterFieldRow>
      ) : null}

      {!nativeLocked && spinoffTrack === "custom" && supportsGateway ? (
        <AdapterFieldRow>
          <span className="text-body text-foreground">
            {_t("adapter.gatewayPreserveTitle")}
          </span>
          <Switch
            checked={spinoffPreserveNative}
            onCheckedChange={setSpinoffPreserveNative}
          />
        </AdapterFieldRow>
      ) : null}

      {spinoffTrack === "direct" && supportsDirect ? (
        <>
          <AdapterFieldRow>
            <span className="text-body text-foreground">{_t("adapter.directUrlLabel")}</span>
            <Input
              readOnly={Boolean(provider)}
              value={profile?.endpoint ?? spinoffDirectUrl}
              onChange={(e) => setSpinoffDirectUrl(e.target.value)}
              placeholder={_t("adapter.directUrlPlaceholder")}
              className="h-8 w-72 font-mono text-label"
            />
          </AdapterFieldRow>
          <AdapterFieldRow>
            <span className="text-body text-foreground">{_t("adapter.directKeyLabel")}</span>
            <Input
              type="password"
              value={spinoffDirectKey}
              onChange={(e) => setSpinoffDirectKey(e.target.value)}
              placeholder={_t("adapter.directKeyPlaceholder")}
              className="h-8 w-72 font-mono text-label"
            />
          </AdapterFieldRow>
        </>
      ) : null}

      <AdapterFieldRow className="items-start py-3">
        <span className="pt-1 text-body text-foreground">
          {_t("adapter.spinoffIconLabel")}
        </span>
        <div className="flex max-w-md flex-col items-end gap-2">
          <div className="flex flex-wrap justify-end gap-1">
            {brandIconPresetKeys.map((presetKey) => {
              const selected = !spinoffCustomIcon && spinoffIconKey === presetKey
              return (
                <Hint key={presetKey} label={presetKey} side="top">
                  <button
                    type="button"
                    aria-label={presetKey}
                    aria-pressed={selected}
                    onClick={() => {
                      setSpinoffIconKey(presetKey)
                      setSpinoffCustomIcon("")
                    }}
                    className={cn(
                      "grid size-7 place-items-center rounded-md border transition-colors",
                      selected
                        ? "border-foreground/35 bg-muted"
                        : "border-border bg-background hover:bg-muted/50"
                    )}
                  >
                    <RuntimeBrandIcon runtimeId={presetKey} className="size-4" />
                  </button>
                </Hint>
              )
            })}
          </div>

          <div className="flex w-full items-center gap-2">
            <div className="grid size-8 shrink-0 place-items-center rounded-lg border border-border bg-muted/40">
              <RuntimeBrandIcon
                runtimeId={runtimeId}
                iconKey={spinoffIconKey}
                customIconUrl={spinoffCustomIcon}
                className="size-4"
              />
            </div>
            <Input
              value={spinoffCustomIcon}
              onChange={(e) => setSpinoffCustomIcon(e.target.value)}
              placeholder={_t("adapter.spinoffCustomIconPlaceholder")}
              className="h-8 flex-1 font-mono text-label"
            />
            <input
              ref={iconFileRef}
              type="file"
              accept="image/*,.svg"
              className="hidden"
              onChange={handleUploadCustomIcon}
            />
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => iconFileRef.current?.click()}
            >
              <UploadIcon />
              {_t("adapter.spinoffUploadIcon")}
            </Button>
          </div>
        </div>
      </AdapterFieldRow>

      <AdapterFieldRow className="justify-end gap-2 bg-foreground/[0.015]">
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={submitting}
          onClick={onCancel}
        >
          {_t("adapter.spinoffCollapse")}
        </Button>
        <Button
          type="button"
          size="sm"
          disabled={!spinoffName.trim() || submitting || Boolean(provider && (!profile || !spinoffDirectKey.trim()))}
          onClick={() => void handleCreateDerivedProfile()}
        >
          {_t("adapter.spinoffCreateBtn")}
        </Button>
      </AdapterFieldRow>
    </>
  )
}
