// L42：安装与更新的「高级」——默认收起；下载来源、渠道、版本、镜像前缀、下载代理改了即存在这个适配器上（空 = 默认最佳方案），
// 安装位置只读。

import * as React from "react"
import { ChevronRightIcon } from "lucide-react"

import { Input } from "@vantaloom/ui/components/input"
import { OptionSelect } from "@vantaloom/ui/components/option-select"

import { NetworkProxySelect, useNetworkProxySnapshot } from "@vantaloom/plugin-sdk/plugins/network-proxy/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import type { AcpRuntimeOverride, AgentInstallSourceInfo } from "../../modules/acp/api"
import { NS } from "../i18n"
import { AdapterFieldRow } from "./adapter-card"

const KNOWN_SOURCES = new Set([
  "official",
  "github",
  "github-mirror",
  "npm-mirror",
  "npm-tencent",
  "npm-huawei",
  "npm",
])
const KNOWN_CHANNELS = new Set(["stable", "latest"])

function TextSettingRow({
  label,
  value,
  placeholder,
  onCommit,
}: {
  label: string
  value: string
  placeholder?: string
  onCommit: (next: string) => void
}) {
  const [draft, setDraft] = React.useState(value)
  React.useEffect(() => setDraft(value), [value])
  return (
    <AdapterFieldRow>
      <span className="shrink-0 text-body text-foreground">{label}</span>
      <Input
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={() => {
          if (draft.trim() !== value) onCommit(draft.trim())
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter") e.currentTarget.blur()
        }}
        placeholder={placeholder}
        aria-label={label}
        className="h-8 w-64 font-mono text-label"
      />
    </AdapterFieldRow>
  )
}

export function RuntimeInstallAdvanced({
  runtimeId,
  sources,
  override,
  installDir,
  savePatch,
}: {
  runtimeId: string
  sources: readonly AgentInstallSourceInfo[]
  override: AcpRuntimeOverride | undefined
  installDir: string | undefined
  savePatch: (patch: AcpRuntimeOverride) => Promise<boolean>
}) {
  const _t = useT(NS)
  const proxySnap = useNetworkProxySnapshot()
  const [open, setOpen] = React.useState(false)
  if (sources.length === 0) return null

  const defaultSource = sources[0]!
  const source = sources.find((s) => s.id === override?.installSource) ?? defaultSource
  const sourceLabel = (id: string) => (KNOWN_SOURCES.has(id) ? _t(`install.source.${id}`) : id)
  const channelLabel = (id: string) => (KNOWN_CHANNELS.has(id) ? _t(`install.channel.${id}`) : id)
  const channel = override?.installChannel || source.defaultChannel || source.channels[0] || ""

  return (
    <>
      <AdapterFieldRow>
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen((v) => !v)}
          className="flex min-w-0 flex-1 items-center gap-2 text-left text-body text-foreground"
        >
          <ChevronRightIcon className="vtl-disclosure size-4 shrink-0 text-muted-foreground" data-open={open} />
          {_t("install.advanced")}
        </button>
      </AdapterFieldRow>
      {open ? (
        <>
          <AdapterFieldRow>
            <span className="shrink-0 text-body text-foreground">{_t("install.sourceLabel")}</span>
            <OptionSelect
              size="sm"
              className="w-64"
              aria-label={_t("install.sourceLabel")}
              value={source.id}
              onValueChange={(next) =>
                void savePatch({
                  runtimeId,
                  installSource: next === defaultSource.id ? "" : next,
                  installChannel: "",
                })
              }
              options={sources.map((s) => ({ value: s.id, label: sourceLabel(s.id) }))}
            />
          </AdapterFieldRow>
          {source.channels.length > 0 ? (
            <AdapterFieldRow>
              <span className="shrink-0 text-body text-foreground">{_t("install.channelLabel")}</span>
              <OptionSelect
                size="sm"
                className="w-64"
                aria-label={_t("install.channelLabel")}
                value={channel}
                onValueChange={(next) =>
                  void savePatch({
                    runtimeId,
                    installChannel: next === source.defaultChannel ? "" : next,
                  })
                }
                options={source.channels.map((c) => ({ value: c, label: channelLabel(c) }))}
              />
            </AdapterFieldRow>
          ) : null}
          {source.needsMirrorPrefix ? (
            <TextSettingRow
              label={_t("install.mirrorLabel")}
              value={override?.installMirrorPrefix ?? ""}
              placeholder="https://"
              onCommit={(next) => void savePatch({ runtimeId, installMirrorPrefix: next })}
            />
          ) : null}
          {source.supportsVersionPin ? (
            <TextSettingRow
              label={_t("install.versionLabel")}
              value={override?.installVersionPin ?? ""}
              placeholder={_t("install.versionPlaceholder")}
              onCommit={(next) => void savePatch({ runtimeId, installVersionPin: next })}
            />
          ) : null}
          {proxySnap.enabled ? (
            <AdapterFieldRow>
              <span className="shrink-0 text-body text-foreground">{_t("install.proxyLabel")}</span>
              <NetworkProxySelect
                value={override?.installProxyId || "default"}
                ariaLabel={_t("install.proxyLabel")}
                onChange={(next) =>
                  void savePatch({ runtimeId, installProxyId: next === "default" ? "" : next })
                }
                className="w-64"
              />
            </AdapterFieldRow>
          ) : null}
          {installDir ? (
            <AdapterFieldRow>
              <span className="shrink-0 text-body text-foreground">{_t("install.dirLabel")}</span>
              <span className="min-w-0 truncate font-mono text-label text-muted-foreground">{installDir}</span>
            </AdapterFieldRow>
          ) : null}
        </>
      ) : null}
    </>
  )
}
