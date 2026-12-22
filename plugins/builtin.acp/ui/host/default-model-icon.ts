// 名为 `default` 的模型画什么图标：按会话的智能体在 ACP_AGENT_KINDS 里找（各独立智能体插件登记）。

import type { ModelIconComponent } from "@vantaloom/plugin-sdk/plugins/model-gateway/model-icon"

import { type AcpAgentKindEntry, pickAcpAgentKind } from "../modules/acp/extension-points"

/**
 * runtimeId 传基础智能体 id（没有就传运行时 id）：派生智能体 `<基础 id>--…` 跟着基础智能体走。
 * 没有登记（Vantaloom、自定义客户端、对应智能体插件已停用）就是 undefined——不画。
 */
export function pickAgentDefaultModelIcon(
  entries: ReadonlyArray<Pick<AcpAgentKindEntry, "runtimeId" | "defaultModelIcon">>,
  runtimeId: string | undefined
): ModelIconComponent | undefined {
  return pickAcpAgentKind(entries, runtimeId)?.defaultModelIcon
}
