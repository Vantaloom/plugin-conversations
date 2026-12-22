// 输入框「/」菜单里的智能体命令：会话连着的智能体自己报的斜杠命令（ACP available_commands_update，acp-host
// ListAgentCommands 给），选中后以「/名字 参数」作为消息正文发给智能体，由它自己执行。「压缩上下文」一直在：
// 宿主对每个智能体都做得了（智能体没有原生压缩时换会话注入摘要）。照旧版（H9）：/compact、/plan 在第一层，其余收在命名空间
// 「/command」下（选中或打「/command 」按名字筛）；打的字谁也不匹配时按名字平铺。

import { create } from "@bufbuild/protobuf"
import { AcpHostService, CommandMetaSchema, ListAgentCommandsRequestSchema, QosTier } from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

import type { PromptCommandItem } from "../../../builtin.conversations/ui/modules/composer/api"
import type { ComposerCommandSource } from "../../../builtin.conversations/ui/modules/conversation/extension-points"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"

interface AgentCommandInfo {
  name: string
  description: string
  inputHint: string
}

const CACHE_MS = 4000
const NAMESPACE = "command"
/** 留在「/」第一层的：宿主的压缩、Vantaloom 统一的计划轮（其余智能体命令在「/command」下，H9 照旧版）。 */
const TOP_LEVEL = new Set(["compact", "plan"])

function matches(query: string, ...fields: string[]): boolean {
  const q = query.trim().toLowerCase()
  return !q || fields.some((f) => f.toLowerCase().includes(q))
}

export function agentCommandSource(ctx: Context): ComposerCommandSource {
  const cache = new Map<string, { at: number; commands: Promise<AgentCommandInfo[]> }>()

  const load = (conversationId: string): Promise<AgentCommandInfo[]> => {
    const hit = cache.get(conversationId)
    if (hit && Date.now() - hit.at < CACHE_MS) return hit.commands
    const record = ctx.conversations?.get(conversationId).record
    const nodeId = ctx.backend?.normalizeNodeId
      ? ctx.backend.normalizeNodeId(record?.machine)
      : (record?.machine || "local")
    const commands = ctx.backend.transport
      .client(AcpHostService)
      .listAgentCommands(
        create(ListAgentCommandsRequestSchema, {
          meta: create(CommandMetaSchema, { commandId: `cmds-${Date.now()}`, qos: QosTier.P1_CONTROL, targetNodeId: nodeId }),
          conversationId,
          runtimeId: record?.runtime ?? "",
        }),
        nodeId !== "local" ? { headers: { "X-Vantaloom-Node-Id": nodeId } } : undefined
      )
      .then((res) => res.commands.map((c) => ({ name: c.name, description: c.description, inputHint: c.inputHint })))
    cache.set(conversationId, { at: Date.now(), commands })
    commands.catch(() => cache.delete(conversationId))
    return commands
  }

  const toItem = (c: AgentCommandInfo): PromptCommandItem => ({
    id: `agent-command:${c.name}`,
    kind: "slash",
    insert: `/${c.name}`,
    display: c.name,
    description: c.description || undefined,
    group: t(NS, "composer.cmdGroupAgent"),
    headOnly: true,
    ...(c.inputHint ? { headHint: c.inputHint } : {}),
  })
  const commandsOf = async (conversationId: string) => {
    const commands = await load(conversationId)
    const all: AgentCommandInfo[] = commands.some((c) => c.name === "compact")
      ? commands
      : [{ name: "compact", description: t(NS, "composer.cmdCompactDesc"), inputHint: "" }, ...commands]
    return { top: all.filter((c) => TOP_LEVEL.has(c.name)), rest: all.filter((c) => !TOP_LEVEL.has(c.name)) }
  }

  return {
    id: "agent-commands",
    order: 10,
    trigger: "slash",
    async search(query, { conversationId }) {
      const { top, rest } = await commandsOf(conversationId)
      const items = top.filter((c) => matches(query, c.name, c.description)).map(toItem)
      if (rest.length === 0) return items
      if (matches(query, NAMESPACE, t(NS, "composer.cmdNamespace"))) {
        items.push({
          id: "ns:command",
          kind: "slash",
          insert: "/command",
          display: NAMESPACE,
          description: t(NS, "composer.cmdNamespace"),
          group: t(NS, "composer.cmdGroupCommands"),
          namespace: true,
          argProviderId: NAMESPACE,
          headOnly: true,
        })
        return items
      }
      // 打的字不是命名空间：智能体命令按名字平铺，选中直接落成「/名字」。
      return [...items, ...rest.filter((c) => matches(query, c.name, c.description)).map(toItem)]
    },
    async args(argProviderId, query, { conversationId }) {
      if (argProviderId !== NAMESPACE) return []
      const { rest } = await commandsOf(conversationId)
      return rest.filter((c) => matches(query, c.name, c.description)).map(toItem)
    },
  }
}
