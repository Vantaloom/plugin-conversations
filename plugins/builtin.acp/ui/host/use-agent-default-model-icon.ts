import { useContributions } from "@vantaloom/workbench-kernel"

import type { ModelIconComponent } from "@vantaloom/plugin-sdk/plugins/model-gateway/model-icon"

import { pickAgentDefaultModelIcon } from "./default-model-icon"
import { ACP_AGENT_KINDS, type AcpAgentKindEntry } from "../modules/acp/extension-points"

/** 这个智能体名为 `default` 的模型用的图标（随独立智能体插件启停自动更新）。 */
export function useAgentDefaultModelIcon(runtimeId: string | undefined): ModelIconComponent | undefined {
  const entries = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  return pickAgentDefaultModelIcon(entries, runtimeId)
}
