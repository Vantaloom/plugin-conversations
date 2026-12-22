// 收件箱的界面：左侧的收件箱，和对话里排队等着发送的消息。

import type { Context } from "@vantaloom/workbench-kernel"

import * as inbox from "./inbox/index"
import * as queue from "./queue/index"

export function apply(ctx: Context): void {
  ctx.plugin(inbox)
  ctx.plugin(queue)
}
