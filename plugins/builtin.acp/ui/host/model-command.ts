// 「/model」：输入框模型菜单的另一个入口。「/model 筛选」列出的就是模型菜单里这个会话能选的模型，选中落成
// `/model:"渠道名:模型名"` 记号；发送时在本地拦下、走模型菜单同一个切换（不发消息）。记号文法与
// shared/prompt-token-parse.ts 的 MODEL_COMMAND_REGEX 一致。智能体自己报的同名命令不显示：会话用哪个模型以
// 输入框为准（每一轮都按它设给智能体）。

import type * as React from "react"

import type { PromptCommandItem, PromptCommandProviders } from "../../../builtin.conversations/ui/modules/composer/api"

/** 模型菜单里一个可选的模型：name = 记号上显示、也用来认的名字（网关模型「渠道名:模型名」，其余就是模型名）。 */
export interface ModelCommandChoice {
  id: string
  name: string
  icon?: React.ReactNode
}

export const MODEL_COMMAND_ARG_PROVIDER = "acp.model"

/** 选中一个模型时落进输入框的记号（一律引号形态；名字本身带引号时退回模型 id 的裸形态）。 */
export function modelTokenLiteral(choice: ModelCommandChoice): string {
  const name = choice.name.trim()
  if (name && !name.includes('"')) return `/model:"${name}"`
  return `/model:${choice.id.replace(/\s+/g, "_")}`
}

export type ModelCommand =
  | { kind: "switch"; ref: string }
  /** 只有「/model」，没选模型。 */
  | { kind: "usage" }
  /** 模型记号后面还跟了别的字。 */
  | { kind: "notAlone" }

/** 认出一条要在本地处理的 /model 消息；不是 /model 消息时返回 null（照常发送）。 */
export function parseModelCommand(text: string): ModelCommand | null {
  const trimmed = text.trim()
  const token = /^\/model:(?:"([^"]+)"|([^\s"]+))/.exec(trimmed)
  if (token) {
    if (trimmed.length > token[0].length) return { kind: "notAlone" }
    return { kind: "switch", ref: (token[1] ?? token[2] ?? "").trim() }
  }
  if (trimmed === "/model") return { kind: "usage" }
  const typed = /^\/model\s+(.+)$/s.exec(trimmed)
  if (typed) return { kind: "switch", ref: (typed[1] ?? "").trim() }
  return null
}

/** 按名字或模型 id 找（不分大小写，重名取第一个）。 */
export function resolveModelRef(
  ref: string,
  choices: readonly ModelCommandChoice[]
): ModelCommandChoice | undefined {
  const want = ref.trim().toLowerCase()
  if (!want) return undefined
  return (
    choices.find((c) => c.name.trim().toLowerCase() === want) ??
    choices.find((c) => c.id.toLowerCase() === want || c.id.replace(/\s+/g, "_").toLowerCase() === want)
  )
}

/** 往输入框的「/」菜单加「/model」，并接上它的模型候选；智能体自己报的 /model 去掉。 */
export function withModelCommand(
  base: PromptCommandProviders | undefined,
  getChoices: () => readonly ModelCommandChoice[],
  text: { description: string; group: string }
): PromptCommandProviders {
  const modelItem: PromptCommandItem = {
    id: "acp.model",
    kind: "slash",
    insert: "/model",
    display: "model",
    description: text.description,
    group: text.group,
    headOnly: true,
    namespace: true,
    argProviderId: MODEL_COMMAND_ARG_PROVIDER,
  }
  return {
    ...base,
    slash: async (query) => {
      const items = ((await base?.slash?.(query)) ?? []).filter((item) => item.insert !== "/model")
      const q = query.trim().toLowerCase()
      const matches =
        getChoices().length > 0 &&
        (!q || "model".includes(q) || text.description.toLowerCase().includes(q))
      if (!matches) return items
      // 跟在同组（智能体命令）最后一条后面；没有同组就放最前。
      let at = 0
      items.forEach((item, index) => {
        if (item.group === text.group) at = index + 1
      })
      return [...items.slice(0, at), modelItem, ...items.slice(at)]
    },
    slashArg: async (providerId, argQuery) => {
      if (providerId !== MODEL_COMMAND_ARG_PROVIDER) {
        return (await base?.slashArg?.(providerId, argQuery)) ?? []
      }
      const q = argQuery.trim().toLowerCase()
      return getChoices()
        .filter((c) => !q || c.name.toLowerCase().includes(q) || c.id.toLowerCase().includes(q))
        .map(
          (c): PromptCommandItem => ({
            id: `acp.model:${c.id}`,
            kind: "slash",
            insert: modelTokenLiteral(c),
            display: c.name,
            ...(c.icon ? { icon: c.icon } : {}),
          })
        )
    },
  }
}
