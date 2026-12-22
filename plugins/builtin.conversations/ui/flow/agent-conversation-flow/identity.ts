import * as React from "react"

/**
 * 这条对话流是「谁」在说（宿主提供；没提供就是旧版写法：回复下面一行时间 / 模型 / 操作）。
 * 提供了以后，每条回复左边挂头像、上面一行名字 + 时间，悬停右上角出操作条；整列文字往右让出一段留白给头像
 * （所有行一起让，正文、工具行、「工作了」组对齐在同一条文字列上）。
 */
export interface FlowIdentity {
  /** 名字（今天 = 会话名）。 */
  name: string
  /** 当前会话默认/兜底的模型显示名（当历史回复未单独落盘 event.modelRef 时悬停对话名回退展示）。 */
  defaultModelLabel?: string
  /** 名字着色用的色相，与头像同一个（oklch 的 h）。 */
  hue: number
  /** 画头像：回复旁边 28px；「工作了」组竖线上的定位点 12px；还没开口时 animate = 等待动画。 */
  renderAvatar: (options: { size: number; animate?: boolean }) => React.ReactNode
  /** 画别的会话（来信的发件人）的头像：同一套几何头像，按对方的会话 id 分配。 */
  renderPeerAvatar: (peerId: string, options: { size: number }) => React.ReactNode
  /** 别的会话的色相（来信行里对方名字的着色）。 */
  peerHue: (peerId: string) => number
}

export const FlowIdentityContext = React.createContext<FlowIdentity | null>(null)

/**
 * 在哪种组里面："round" = 「工作了」组（回复是中间汇报：不挂头像、不出名字行，竖线上挂一个小头像当定位点）；
 * "tools" = 工具折叠组；false = 不在组里。
 */
export const FlowNestedContext = React.createContext<false | "round" | "tools">(false)

/** 这个会话现在有没有一轮在跑：没有时，存储里仍是「进行中 / 等待」的东西都没人在等了（运行活不过重启）。 */
export const FlowRunningContext = React.createContext(false)
