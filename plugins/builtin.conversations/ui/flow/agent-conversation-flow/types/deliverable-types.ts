import type * as React from "react"

import type { FileRef } from "../file-refs"
import type { SessionLink } from "../session-links"

export type { FileRef } from "../file-refs"
export type { SessionLink } from "../session-links"

export type AgentDeliverableKind =
  | "local-file"
  | "remote-file"
  | "url"
  | "service"

export type AgentDeliverableOpenRequest = {
  /** The link/image target exactly as written in the markdown. */
  target: string
  /** Classified target kind (local file / remote file / http(s) url). */
  kind: AgentDeliverableKind
  /** Human label (the link text or filename) for toasts. */
  label: string
}

/**
 * 回复里的会话链接（L55，session-links.ts）：宿主给 token 的字、图标与点了怎么打开。不给 = 会话链接按普通链接画。
 * 行高预测也按 label 算宽（row-layout），所以同一状态 label 每次给同一个字。
 */
export type AgentSessionLinks = {
  /** token 上的字：会话当前标题，带轮次的后面接「第 N 轮」（还不知道第几轮时只有标题）；会话不在会话记录里给 null。 */
  label: (link: SessionLink) => string | null
  /** 会话记录、轮次号变了就通知（token 重读 label）。 */
  subscribe: (listener: () => void) => () => void
  /** token 前面的智能体图标：填满外面给的图标盒（和文件引用的图标一样大）。 */
  renderIcon: (link: SessionLink) => React.ReactNode
  /** 点了：打开那个会话（带轮次的滚到那一轮）；找不到就提示，不跳。 */
  open: (link: SessionLink) => void
}

export type AgentDeliverableContext = {
  /** Turn an image target into a loadable <img src> (local→raw, remote→proxy raw, url/data→as-is). */
  resolveImageSrc?: (target: string) => string
  /** 同步给不出地址的图片（比如会话 downloads 里的附件）：异步读出来，给一个 blob URL。 */
  loadImageSrc?: (target: string) => Promise<string>
  /** Open a non-image deliverable (reveal local / preview-or-download remote / browser url). */
  onOpen?: (request: AgentDeliverableOpenRequest) => void
  /** Classify a target into local-file / remote-file / url (depends on conversation machine). */
  classify?: (target: string) => AgentDeliverableKind
  /** 下载交付文件（取 raw 字节走下载管理器；挂载盘先认领到本机）。 */
  onDownload?: (request: AgentDeliverableOpenRequest) => void
  /** 在侧边卡片里打开（文本 / 图片 / 视频 / pdf 走就地阅读卡，本机服务走预览卡）。 */
  onOpenInSideCard?: (request: AgentDeliverableOpenRequest) => void
  /** 这一个交付物侧边卡片渲染得了吗（缺省 = 不提供「在侧边卡片打开」）。 */
  canOpenInSideCard?: (request: AgentDeliverableOpenRequest) => boolean
  /** 「在资源管理器中打开」可用：有本机运行时的环境（桌面壳），纯浏览器没有。 */
  canReveal?: boolean
  /** 在文件管理器里定位交付文件。 */
  onReveal?: (request: AgentDeliverableOpenRequest) => void
  /** 点回复里的文件引用（L68）：新标签页打开；点的时候才去找文件，找不到给提示。 */
  onOpenFileRef?: (ref: FileRef) => void
  /** 右键文件引用「在文件浏览器中定位」；定位不到给提示。 */
  onRevealFileRef?: (ref: FileRef) => void
  /** 点产物标记 / 产物卡片：侧边打开这个产物的预览标签页。 */
  onOpenArtifact?: (artifact: { id: string; name: string }) => void
  /** 右键产物「在文件浏览器中定位」（交付时读的源文件）；定位不到给提示。 */
  onRevealArtifact?: (artifactId: string) => void
  /** 产物卡片的预览内容（同一份状态每次给同一个对象，变了经 subscribeArtifactContent 通知）。 */
  artifactContent?: (artifactId: string) => FlowArtifactContent
  subscribeArtifactContent?: (listener: () => void) => () => void
  /** 回复里的会话链接（L55）。 */
  sessionLinks?: AgentSessionLinks
}

/** 一个产物的内容：文字（文本、SVG、HTML）或能放进 src 的地址（图片）。 */
export type FlowArtifactContent = {
  loading: boolean
  error?: string
  text?: string
  url?: string
}
