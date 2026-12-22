import * as React from "react"

import { compactPathListTitle } from "./path-title"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"

// 工具行标题：整串都是地址（machine://… 的文件/目录列表）时只显示文件名，
// 完整地址进悬停说明；其余标题原样（判定与压缩规则见 path-title.ts）。
//
// 用 <bdi> 而不是 <span>：工具行的 CSS 把行内的 span 一律当「动词」弱化成
// 灰色（.vtl-agent-event-read-line span），标题不能落进那条选择器；bdi 本身也
// 正是给文件名这类方向未知的文本用的。
function PathAwareTitle({ title }: { title: string | undefined }) {
  const compact = compactPathListTitle(title)
  if (!compact.full) {
    return <>{title}</>
  }
  return (
    <Hint label={compact.full} side="top">
      <bdi>{compact.text}</bdi>
    </Hint>
  )
}

export { PathAwareTitle }
