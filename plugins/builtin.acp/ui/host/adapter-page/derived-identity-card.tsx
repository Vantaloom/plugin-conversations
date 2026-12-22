import * as React from "react"
import { UploadIcon } from "lucide-react"
import { useContributions } from "@vantaloom/workbench-kernel"

import { Button } from "@vantaloom/ui/components/button"
import { Input } from "@vantaloom/ui/components/input"
import { toast } from "@vantaloom/ui/components/sonner"
import { cn } from "@vantaloom/ui/lib/utils"

import { NetworkProxySelect, useNetworkProxySnapshot } from "@vantaloom/plugin-sdk/plugins/network-proxy/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  type AcpRuntimeOverride,
  type AgentRuntime,
  RuntimeBrandIcon,
  useBrandIconPresetKeys,
} from "../../modules/acp/api"
import {
  ACP_AGENT_KINDS,
  type AcpAgentKindEntry,
  pickAcpAgentKind,
} from "../../modules/acp/extension-points"
import { NS } from "../i18n"
import { AdapterCardShell, AdapterFieldRow } from "./adapter-card"

export const MAX_ICON_FILE_BYTES = 256 * 1024

export function DerivedProfileIdentityCard({
  runtimeId,
  baseRuntimeId,
  runtime,
  override,
  savePatch,
}: {
  runtimeId: string
  baseRuntimeId: string
  runtime: AgentRuntime | undefined
  override: AcpRuntimeOverride | undefined
  savePatch: (patch: AcpRuntimeOverride) => Promise<boolean>
}) {
  const _t = useT(NS)
  const proxySnap = useNetworkProxySnapshot()
  const brandIconPresetKeys = useBrandIconPresetKeys()
  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const iconFileRef = React.useRef<HTMLInputElement | null>(null)
  const currentName = override?.displayName ?? runtime?.name ?? runtimeId
  const currentAlias = override?.launchAlias ?? runtime?.activeLaunchAlias ?? ""
  const currentIconKey = override?.iconKey ?? runtime?.iconKey ?? baseRuntimeId
  const currentCustomIcon = override?.customIconUrl ?? runtime?.customIconUrl ?? ""
  const isBuiltinBase =
    runtime?.kind === "builtin" ||
    Boolean(pickAcpAgentKind(agentKinds, runtimeId, baseRuntimeId)?.isBuiltinEngine)

  const [nameDraft, setNameDraft] = React.useState(currentName)
  const [aliasDraft, setAliasDraft] = React.useState(currentAlias)
  const [customIconDraft, setCustomIconDraft] = React.useState(currentCustomIcon)

  React.useEffect(() => {
    setNameDraft(currentName)
  }, [currentName])

  React.useEffect(() => {
    setAliasDraft(currentAlias)
  }, [currentAlias])

  React.useEffect(() => {
    setCustomIconDraft(currentCustomIcon)
  }, [currentCustomIcon])

  const handleUploadIcon = (event: React.ChangeEvent<HTMLInputElement>) => {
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
        const dataUrl = reader.result
        setCustomIconDraft(dataUrl)
        void savePatch({ runtimeId, customIconUrl: dataUrl })
      }
    }
    reader.onerror = () => {
      toast.error(_t("adapter.spinoffIconReadFailed"))
    }
    reader.readAsDataURL(file)
  }

  return (
    <AdapterCardShell title={_t("adapter.derivedIdentitySection")}>
      <AdapterFieldRow>
        <span className="text-body text-foreground">{_t("adapter.spinoffNameLabel")}</span>
        <Input
          value={nameDraft}
          onChange={(e) => setNameDraft(e.target.value)}
          onBlur={() => {
            const clean = nameDraft.trim()
            if (clean && clean !== currentName) {
              void savePatch({ runtimeId, displayName: clean })
            } else if (!clean) {
              setNameDraft(currentName)
            }
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter") e.currentTarget.blur()
          }}
          placeholder={_t("adapter.spinoffNamePlaceholder")}
          className="h-8 w-72"
        />
      </AdapterFieldRow>

      {!isBuiltinBase ? (
        <AdapterFieldRow>
          <span className="shrink-0 text-body text-foreground">
            {_t("adapter.aliasLabel")}
          </span>
          <Input
            value={aliasDraft}
            onChange={(e) => setAliasDraft(e.target.value)}
            onBlur={() => {
              if (aliasDraft.trim() !== currentAlias) {
                void savePatch({ runtimeId, launchAlias: aliasDraft.trim() })
              }
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter") e.currentTarget.blur()
            }}
            placeholder={_t("adapter.aliasPlaceholder")}
            className="h-8 w-72 font-mono text-label"
          />
        </AdapterFieldRow>
      ) : null}

      {proxySnap.enabled ? (
        <AdapterFieldRow>
          <span className="text-body text-foreground">{_t("adapter.sectionProxy")}</span>
          <NetworkProxySelect
            value={override?.proxyId || runtime?.proxyId || "default"}
            ariaLabel={_t("adapter.sectionProxy")}
            onChange={(nextProxyId) => {
              void savePatch({
                runtimeId,
                proxyId: nextProxyId === "default" ? "" : nextProxyId,
              })
            }}
            className="w-64"
          />
        </AdapterFieldRow>
      ) : null}

      <AdapterFieldRow className="items-start py-3">
        <span className="pt-1 text-body text-foreground">{_t("adapter.spinoffIconLabel")}</span>
        <div className="flex max-w-md flex-col items-end gap-2">
          <div className="flex flex-wrap justify-end gap-1">
            {brandIconPresetKeys.map((presetKey) => {
              const selected = !customIconDraft && currentIconKey === presetKey
              return (
                <Hint key={presetKey} label={presetKey} side="top">
                  <button
                    type="button"
                    aria-label={presetKey}
                    aria-pressed={selected}
                    onClick={() => {
                      setCustomIconDraft("")
                      void savePatch({
                        runtimeId,
                        iconKey: presetKey,
                        customIconUrl: "",
                      })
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
                baseRuntimeId={baseRuntimeId}
                iconKey={currentIconKey}
                customIconUrl={customIconDraft}
                className="size-4"
              />
            </div>
            <Input
              value={customIconDraft}
              onChange={(e) => setCustomIconDraft(e.target.value)}
              onBlur={() => {
                if (customIconDraft.trim() !== currentCustomIcon) {
                  void savePatch({ runtimeId, customIconUrl: customIconDraft.trim() })
                }
              }}
              onKeyDown={(e) => {
                if (e.key === "Enter") e.currentTarget.blur()
              }}
              placeholder={_t("adapter.spinoffCustomIconPlaceholder")}
              className="h-8 flex-1 font-mono text-label"
            />
            <input
              ref={iconFileRef}
              type="file"
              accept="image/*,.svg"
              className="hidden"
              onChange={handleUploadIcon}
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
    </AdapterCardShell>
  )
}
