import { Service } from "cordis"
import type { Context } from "@vantaloom/workbench-kernel"

import { createAcpAgentPlugin, registerAcpAgentKindAndSettings } from "../agent-plugin-kit"

export const AGENT_PLUGIN_KIT_SERVICE = "agentPluginKit"

/** 按接口 1.0 写的智能体插件从 @vantaloom/plugin-sdk 登记，底座把登记转到这里。 */
export class AgentPluginKitService extends Service {
  static provide = AGENT_PLUGIN_KIT_SERVICE

  constructor(ctx: Context) {
    super(ctx, AGENT_PLUGIN_KIT_SERVICE)
  }

  createAcpAgentPlugin = createAcpAgentPlugin
  registerAcpAgentKindAndSettings = registerAcpAgentKindAndSettings
}
