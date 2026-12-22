// 对话的界面：数据服务，会话列表，对话视图，对话流和它的各种行，输入框，智能体的提问与确认，存储占用，顶栏，会话设置，右侧的对话卡片。

import type { Context } from "@vantaloom/workbench-kernel"

import "./conversation.css"
import * as backendNames from "./backend-names"
import * as data from "./data/index"
import * as list from "./list/index"
import * as view from "./view/index"
import * as flow from "./flow/index"
import * as rowsTools from "./rows/tools/index"
import * as rowsPlan from "./rows/plan/index"
import * as rowsAgents from "./rows/agents/index"
import * as rowsRuntime from "./rows/runtime/index"
import * as rowsViews from "./rows/views/index"
import * as composer from "./composer/index"
import * as requests from "./requests/index"
import * as questions from "./questions/index"
import * as storage from "./storage/index"
import * as header from "./header/index"
import * as settings from "./settings/index"
import * as chatCard from "./chat-card/index"

export const provides = [...data.provides]

export function apply(ctx: Context): void {
  ctx.plugin(backendNames)
  ctx.plugin(data)
  ctx.plugin(list)
  ctx.plugin(view)
  ctx.plugin(flow)
  ctx.plugin(rowsTools)
  ctx.plugin(rowsPlan)
  ctx.plugin(rowsAgents)
  ctx.plugin(rowsRuntime)
  ctx.plugin(rowsViews)
  ctx.plugin(composer)
  ctx.plugin(requests)
  ctx.plugin(questions)
  ctx.plugin(storage)
  ctx.plugin(header)
  ctx.plugin(settings)
  ctx.plugin(chatCard)
}
