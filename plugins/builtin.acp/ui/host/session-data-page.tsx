// 会话设置里的「会话数据」页：这个会话的智能体用的系统提示词（按部分：智能体完整提示词 / 官方提示词——不改动、看不到 /
// Vantaloom 追加的）与工具（自带 / Vantaloom 挂的；Vantaloom 挂的可以按会话关掉，下一轮生效）。数据来自 acp-host
// InspectSession（智能体经 _vantaloom/session/inspect 自报，报不了时只有宿主知道的部分）。

import * as React from "react"
import { create } from "@bufbuild/protobuf"
import {
  AcpHostService,
  CommandMetaSchema,
  InspectSessionRequestSchema,
  type InspectSessionResponse,
  QosTier,
  SetSessionToolEnabledRequestSchema,
} from "@vantaloom/contracts"
import { CopyIcon, FileTextIcon, Loader2Icon, WrenchIcon } from "lucide-react"
import { useWorkbench } from "@vantaloom/workbench-kernel"

import { toast } from "@vantaloom/ui/components/sonner"
import { Switch } from "@vantaloom/ui/components/switch"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { useConversation } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { toolSwitchFailure } from "./tool-switch-error"

function meta(nodeId = "local") {
  return create(CommandMetaSchema, {
    commandId: `inspect-${Date.now()}`,
    qos: QosTier.P1_CONTROL,
    targetNodeId: nodeId || "local",
  })
}

export function SessionDataPage({ conversationId }: { conversationId: string }) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const machine = useConversation(conversationId).record.machine
  const nodeId = ctx.backend.normalizeNodeId(machine)
  const rpc = React.useMemo(() => ctx.backend.forNode(nodeId).transport.client(AcpHostService), [ctx, nodeId])
  const [data, setData] = React.useState<InspectSessionResponse | null>(null)
  const [error, setError] = React.useState<string | null>(null)
  const [busy, setBusy] = React.useState<string | null>(null)

  const load = React.useCallback(async () => {
    try {
      setError(null)
      setData(await rpc.inspectSession(create(InspectSessionRequestSchema, { meta: meta(nodeId), conversationId })))
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    }
  }, [rpc, nodeId, conversationId])

  React.useEffect(() => {
    void load()
  }, [load])

  const toggle = async (name: string, enabled: boolean) => {
    setBusy(name)
    try {
      await rpc.setSessionToolEnabled(
        create(SetSessionToolEnabledRequestSchema, {
          meta: meta(nodeId),
          conversationId,
          toolName: name,
          enabled,
        })
      )
      await load()
    } catch (err) {
      const failure = toolSwitchFailure(err)
      toast.error(failure.key === "sessionData.toggleBusy" ? _t(failure.key) : _t(failure.key, { error: failure.error }))
    } finally {
      setBusy(null)
    }
  }

  if (error) return <p className="text-label text-destructive">{error}</p>
  if (!data) return <p className="text-label text-muted-foreground">{_t("sessionData.loading")}</p>

  return (
    <div className="flex flex-col gap-4">
      <section className="overflow-hidden rounded-xl border border-border">
        <header className="flex h-11 items-center gap-2 border-b border-border px-4 text-body font-semibold text-foreground [&_svg]:size-4 [&_svg]:text-muted-foreground">
          <FileTextIcon />
          {_t("sessionData.prompt")}
          {!data.connected ? <span className="ml-auto text-label font-normal text-muted-foreground">{_t("sessionData.notConnected")}</span> : null}
        </header>
        {data.prompt.length === 0 ? (
          <p className="px-4 py-3 text-label text-muted-foreground">{_t("sessionData.noPrompt")}</p>
        ) : (
          data.prompt.map((part, i) => (
            <div key={`${part.label}-${i}`} className="flex flex-col gap-1.5 border-b border-border/60 px-4 py-3 last:border-b-0">
              <div className="flex items-center gap-2 text-label">
                <span className="text-foreground">{_t(`sessionData.part.${part.label}`)}</span>
                {part.visible ? (
                  <Hint label={_t("sessionData.copy")} side="top">
                    <button
                      type="button"
                      aria-label={_t("sessionData.copy")}
                      className="ml-auto rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground [&_svg]:size-3.5"
                      onClick={() => void copyTextToClipboard(part.text)}
                    >
                      <CopyIcon />
                    </button>
                  </Hint>
                ) : (
                  <span className="ml-auto text-muted-foreground">{_t("sessionData.hidden")}</span>
                )}
              </div>
              {part.visible ? (
                <pre className="max-h-72 overflow-auto rounded-lg bg-muted/40 px-3 py-2 font-mono text-caption whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">
                  {part.text}
                </pre>
              ) : null}
            </div>
          ))
        )}
      </section>

      <section className="overflow-hidden rounded-xl border border-border">
        <header className="flex h-11 items-center gap-2 border-b border-border px-4 text-body font-semibold text-foreground [&_svg]:size-4 [&_svg]:text-muted-foreground">
          <WrenchIcon />
          {_t("sessionData.tools")}
          <span className="ml-auto text-label font-normal tabular-nums text-muted-foreground">{data.tools.length}</span>
        </header>
        {data.tools.length === 0 ? (
          <p className="px-4 py-3 text-label text-muted-foreground">{_t("sessionData.noTools")}</p>
        ) : (
          <ul>
            {data.tools.map((tool) => (
              <li key={`${tool.source}:${tool.name}`} className="flex min-h-10 items-center gap-3 border-b border-border/60 px-4 py-1.5 text-label last:border-b-0">
                <span className="shrink-0 font-mono text-foreground">{tool.name}</span>
                {tool.description ? (
                  <Hint label={tool.description} side="top">
                    <span className="min-w-0 flex-1 truncate text-muted-foreground">{tool.description}</span>
                  </Hint>
                ) : (
                  <span className="flex-1" />
                )}
                <span className="shrink-0 text-muted-foreground">{_t(`sessionData.source.${tool.source}`)}</span>
                {tool.togglable ? (
                  busy === tool.name ? (
                    <Loader2Icon className="size-4 shrink-0 animate-spin text-muted-foreground" />
                  ) : (
                    <Switch checked={tool.enabled} onCheckedChange={(on) => void toggle(tool.name, on)} />
                  )
                ) : null}
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  )
}
