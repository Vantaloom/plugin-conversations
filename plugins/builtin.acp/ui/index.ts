// 智能体宿主的界面：智能体的设置与启动参数，后台命令，子代理，左轨的智能体列表。

import type { Context } from "@vantaloom/workbench-kernel"

import * as host from "./host/index"
import * as processes from "./processes/index"
import * as subagents from "./subagents/index"
import * as presets from "./presets/index"

export const provides = [...host.provides]

export function apply(ctx: Context): void {
  ctx.plugin(host)
  ctx.plugin(processes)
  ctx.plugin(subagents)
  ctx.plugin(presets)
}
