import * as React from "react"
import type { ComposerSendKeyMode } from "@vantaloom/ui/lib/composer-send-key"

type AgentInputOption = {
  id: string
  label: React.ReactNode
  description?: React.ReactNode
  icon?: React.ReactNode
  /**
   * 标签**后面**的小徽标（模型菜单用它标视觉模型）。刻意与 label 分开：
   * label 必须保持字符串——触发按钮的显示文字、`/model` 的名字匹配、命令补全
   * 全都按字符串走，把徽标塞进 label 会让触发按钮退化成显示裸 ref。
   */
  badge?: React.ReactNode
  /**
   * 名字**前面**的灰色前缀（模型菜单写渠道名：同一个模型挂在几个渠道上时靠它分）。和 label 分开的理由同 badge；
   * 菜单项里画在名字前，触发按钮放不下，只进它的提示气泡。
   */
  prefix?: string
  disabled?: boolean
  /**
   * "warning" renders the option (menu row + selected trigger) in amber — a
   * choice that loosens the default (自动模式: 不弹审批卡).
   * "danger" renders it in red — a choice that removes the safety net entirely
   * (危险模式: 一道门都没有).
   */
  tone?: "default" | "warning" | "danger"
  /**
   * Progressive disclosure: the option is hidden from the menu unless the
   * CURRENTLY SELECTED option's id is in this list (it is always shown while it
   * is itself selected, otherwise the trigger would mislabel it).
   *
   * 无限制模式 uses this to stay invisible until the user is already in 危险模式 —
   * it must not sit in the menu tempting a first-time reader.
   */
  revealWhen?: string[]
}

type AgentInputChip = {
  id: string
  label: React.ReactNode
  icon?: React.ReactNode
  tone?: "default" | "muted" | "success" | "warning"
  onRemove?: (id: string) => void
}

type AgentInputContextUsage = {
  used: number
  total: number
  toolCalls: number
  userMessages: number
  other?: number
  label?: React.ReactNode
  onCompress?: () => void
  onCompressPrecise?: () => void
  onCompressExtreme?: () => void
  /**
   * 精确压缩不可用时的原因。非空 = 按钮置灰，hover 说明为什么。
   *
   * 为什么是「一句原因」而不是一个布尔：精确压缩现在由 jev 驱动，而它不可用有
   * 好几种互不相同的成因（没装插件 / 装了没填密钥 / 渠道被停用）。给一个布尔，
   * 界面只能说「不可用」，用户就得自己去猜该修哪儿。
   */
  compressPreciseDisabledReason?: string
  compressing?: boolean
  /**
   * Optional: expand the usage chart into a full context-breakdown card (card
   * mode). When set, the chart becomes clickable and an 「展开详情」 affordance is
   * shown in the popover. The popover's compress buttons keep working regardless.
   */
  onExpand?: () => void
  /**
   * 上下文由哪些东西占着（#211）：弹层里那根条按它分段上色。tokens 是这一段在
   * `used` 里占的量（调用方已按真实拆解的比例折好）；缺席 = 只画一段总量。
   */
  segments?: AgentInputContextSegment[]
  /**
   * 订阅额度条（#211）：有订阅且开着官方渠道时，弹层下面多出 5 小时 / 7 天两根。
   */
  quotas?: AgentInputQuota[]
}

type AgentInputContextSegment = {
  key: string
  label: string
  tokens: number
  /** CSS 颜色（如 var(--chart-1)）。 */
  color: string
}

type AgentInputQuota = {
  key: string
  label: string
  /** 已用百分比 0-100 */
  percent: number
  /** 「1 小时 32 分后重置」之类 */
  detail?: string
}

type AgentInputComposerLabels = {
  placeholder: string
  mode: React.ReactNode
  model: React.ReactNode
  attach: string
  removeChip: string
  removeAttachment: string
  contextUsage: string
  contextUsed: string
  contextTokenSummary: string
  /** 没有窗口大小时（智能体还没报、渠道也没写）：只写用了多少，后面跟这句，不画比例。 */
  contextWindowUnknown: string
  /** 「已用 {used}」——窗口未知时的用量。 */
  contextUsedOnly: string
  toolCalls: string
  userMessages: string
  otherContext: string
  compressContext: string
  compressPrecise: string
  compressExtreme: string
  send: string
  stop: string
  /** 智能体在干活时发送键的提示（发出去的是插话）。 */
  interject: string
}

// A file/image pasted into the composer, or a workspace card dragged into it,
// carried with the next message. kind "workspace"= 已复制进会话草稿
// 目录的导入文件/文件夹：内容不进上下文，只带 draft:// 指针。
type AgentInputAttachment = {
  id: string
  kind: "image" | "file" | "card" | "workspace"
  name: string
  mimeType: string
  /**
   * image: data URL (data:<mime>;base64,<...>) used for preview and sending.
   * 从历史还原、只带 ref 的图片在这里放的是可取的预览 URL（不是 data URL）。
   */
  dataUrl?: string
  /**
   * image: 原图在图片保管库里的地址（temp://images/…，#67）。从历史事件还原进
   * 输入框的图片只带它，发送时后端按地址读回字节，不再把整张图传一遍。
   */
  ref?: string
  /** file/card: the full text content (file body, or serialized card content). */
  text?: string
  /** file: lowercase extension for the square badge, e.g. "txt". */
  ext?: string
  /** card: the workspace card's kind (e.g. "file-tab-viewer"). */
  cardKind?: string
  size?: number
  /** 正文位置标记 label（pic_1 / file_2）：正文中的 `[pic_1]` token 指向本附件。 */
  label?: string
  /** workspace: draft:// 指针（导入落点）。 */
  path?: string
  /** workspace: 目录导入的文件数（单文件 = 1）。 */
  fileCount?: number
  /** workspace: 导入总字节。 */
  totalBytes?: number
  /**
   * 粘贴/拖入的文件（2026-10-13）：原始字节已传进属主机器的附件暂存区，发送时
   * 后端把它复制进会话草稿目录、换成 draft:// 地址。带它的 workspace 附件可以
   * 还没有 path。
   */
  uploadId?: string
  /** uploadId 所在的机器（草稿态换了属主机器要重传）。 */
  uploadMachineId?: string
  /** 正在上传 / 等待上传 / 上传失败；成功后清掉。有它时这条附件还发不出去。 */
  upload?: AgentInputAttachmentUpload
  /** 上传源（只在内存里，用于失败重试与换机器重传；不随消息发送）。 */
  file?: File
  /** 传完后在会话 downloads 里的文件名（删附件、读预览、随消息发送都靠它）。 */
  downloadName?: string
  /** 图片的像素宽高（服务端读出来的）。 */
  width?: number
  height?: number
}

type AgentInputAttachmentUpload = {
  state: "queued" | "uploading" | "failed"
  loaded: number
  total: number
  error?: string
}

type AgentInputComposerSubmitPayload = {
  value: string
  modelId?: string
  permissionModeId?: string
  effort?: string
  attachments?: AgentInputAttachment[]
}

/** 斜杠/@ 命令菜单里的一个候选项（app 提供，composer 纯消费）。 */
type PromptCommandItem = {
  id: string
  kind: "slash" | "file" | "chat"
  /** 补全落进输入框的 wire 原文（如 `/skill:review`、`@"C:\a b"`、`@chat:<id>`）。 */
  insert: string
  /** 行内主显示名。 */
  display: string
  description?: string
  /** 分组小标题（按出现顺序分组渲染）。 */
  group?: string
  /** 头部专属命令：只在「文首且前面无内容」时保留，行尾提示（默认「单独发送」）。 */
  headOnly?: boolean
  /** 覆盖 headOnly 行尾提示文案（如 /plan 取「计划模式」而非「单独发送」——它头部
   *  专属但后面要接任务内容，不是单独发送）。 */
  headHint?: string
  /** 补全后进入参数补全（如 /model 的 ref）：用此 id 调 providers.slashArg。 */
  argProviderId?: string
  /**
   * 命名空间命令（#79，/canvas、/skill、/command）：选中后落成纯文本「/canvas 」
   * 并用 argProviderId 进入参数补全，空格后的整段（可含空格）按名称筛选；在参数
   * 补全里选中候选时，从命名空间的 `/` 到光标整段替换成候选的 insert（按 token
   * 落盘）。没有它的参数补全（/model）照旧：命令是 token、参数是后面的纯文本。
   */
  namespace?: boolean
  icon?: React.ReactNode
}

/** 命令候选提供者（不传 = 命令菜单完全不启用，composer 行为与旧版一致）。 */
type PromptCommandProviders = {
  slash?: (query: string) => Promise<PromptCommandItem[]> | PromptCommandItem[]
  slashArg?: (
    providerId: string,
    argQuery: string
  ) => Promise<PromptCommandItem[]> | PromptCommandItem[]
  at?: (query: string) => Promise<PromptCommandItem[]> | PromptCommandItem[]
}

/** 哪几项设置是「预选，下一轮生效」。 */
type AgentInputPendingSettings = {
  permissionMode?: boolean
  model?: boolean
  effort?: boolean
}

type AgentInputComposerProps = {
  value?: string
  defaultValue?: string
  onValueChange?: (value: string) => void
  permissionModes?: AgentInputOption[]
  permissionModeId?: string
  defaultPermissionModeId?: string
  onPermissionModeChange?: (modeId: string, option: AgentInputOption) => void
  models?: AgentInputOption[]
  modelId?: string
  defaultModelId?: string
  onModelChange?: (modelId: string, option: AgentInputOption) => void
  /** Extra items appended to the bottom of the model menu after a separator
   *  (e.g. 「更改可使用模型」). Rendered inside the dropdown, so pass
   *  DropdownMenuItem-compatible nodes. */
  modelMenuFooter?: React.ReactNode
  /** 模型行的「第二动作」：右键。宿主用它设/取消视觉模型
   *  。菜单不关闭——这是个可反复切换的标记。 */
  onModelOptionContextMenu?: (option: AgentInputOption) => void
  /** When set AND there is no selectable model (empty list or every option
   *  disabled), the model button renders as 「未选择」 and a click fires this
   *  instead of opening the (useless) menu — the app opens its allow-set dialog. */
  onModelMenuEmptyClick?: () => void
  /** 工具行右侧、模型按钮左边的状态指示槽（运行中的实时 tps 计数等）。 */
  statusIndicator?: React.ReactNode
  /** 思考强度 (reasoning/thinking strength) levels. When provided (only the main
   *  conversation dialog does), the model menu grows a "思考强度" submenu listing
   *  these levels; omit them and the submenu is hidden (dispatcher pane, etc.). */
  effortOptions?: AgentInputOption[]
  selectedEffort?: string
  onEffortChange?: (effort: string, option: AgentInputOption) => void
  /** 快速模式（GPT 线）：思考强度卡片标题行的「Fast」切换钮。传了 onChange 才
   *  渲染该钮（否则那个位置保留原本的问号提示）。 */
  fastModeEnabled?: boolean
  onFastModeChange?: (next: boolean) => void
  /**
   * 会话在跑时改了、要到下一轮才生效的设置：那个控件显示新值，但带「预选」的样子（淡一点、虚下划线、悬停提示
   * 「智能体空闲后生效」）；生效后（这一轮用的就是它了 / 智能体空闲了）宿主不再标，样子渐回正常。
   */
  pendingSettings?: AgentInputPendingSettings
  /** Hide the permission-mode + model toolbar menus, leaving only the send arrow
   *  (used by minimal composers like the 旁问 side-query pane, which inherit the
   *  main conversation's model and are always read-only). */
  hideComposerOptions?: boolean
  /** Hide ONLY the permission-mode menu, keeping the model menu visible (used by
   *  the 任务分发 dispatcher pane, whose tools are restricted server-side so the
   *  permission mode is irrelevant, but the user can still pick the model). */
  hidePermissionMode?: boolean
  /**
   * 模式标签旁的一句提示：门实际按哪一档判、为什么（宿主算好传进来）。
   * `locked` = 这条会话上的模式选择器不起作用（子会话跟随主会话），触发按钮
   * 换成只读文字——留一个点了没用的菜单比没有菜单更糟。
   */
  permissionModeNotice?: { text: string; title?: string; locked?: boolean }
  /**
   * Tab：把这条作为「条件触发的待发送消息」放进对话流最下面（先不设条件，不会发出去；点它选条件）。
   * 不传 = Tab 不做这件事。返回 false 表示没接收（输入框不清空）。
   */
  onSchedule?: (payload: AgentInputComposerSubmitPayload) => boolean | void
  contextUsage?: AgentInputContextUsage
  chips?: AgentInputChip[]
  /** 自定义上下文 chip 区（机器 / 文件夹选择器等），渲染在输入框上方。 */
  contextBar?: React.ReactNode
  /** 输入框右上角浮层（如桌宠），站在输入框顶边右侧、与上下文 chip 相对。 */
  cornerSlot?: React.ReactNode
  toolbarExtras?: React.ReactNode
  attachments?: AgentInputAttachment[]
  onAttachmentsChange?: (attachments: AgentInputAttachment[]) => void
  /**
   * 宿主能把文件原样上传到会话属主机器（2026-10-13）。开着时粘贴/拖入的
   * 非图片文件变成「上传中」的附件（宿主负责真正上传、回写进度）；关着时只
   * 收能按 UTF-8 严格解码的文本文件，二进制拒收——按文本读二进制会把它改坏。
   */
  uploadsEnabled?: boolean
  /** 上传失败的附件点了「重试」。 */
  onRetryAttachment?: (attachment: AgentInputAttachment) => void
  /**
   * 用户**亲手**移除了一个附件。发送/入队清空输入框不会调它——宿主据此中止
   * 上传、清理暂存，而不会误删一个正要随消息发出的上传。
   *   - "explicit"：点了 chip 的 ×，可以连暂存的副本一起丢；
   *   - "token"：删掉了正文里它的 [label]，撤销还能找回来，只中止在途上传。
   */
  onAttachmentRemoved?: (
    attachment: AgentInputAttachment,
    reason: "explicit" | "token"
  ) => void
  /**
   * App-level parser for a workspace-card drop. When provided, the composer
   * surface becomes a drop target: on drop it calls this with the drag event and,
   * if it returns an attachment, prevents default and appends it. Kept app-level
   * so @vantaloom/ui never needs to know the app's drag MIME types.
   */
  onCardDrop?: (event: React.DragEvent) => AgentInputAttachment | null
  /**
   * 斜杠/@ 命令菜单的候选提供者。传入后：输入 `/`（文首或空白后）拉 slash
   * 候选、`@` 拉 at 候选、带 argProviderId 的命令补全后继续拉 slashArg 参数
   * 候选；不传则菜单完全不启用。
   */
  commandProviders?: PromptCommandProviders
  actions?: React.ReactNode
  footer?: React.ReactNode
  running?: boolean
  /**
   * True while a stop request is in flight (clicked, run not yet idle) — the
   * stop button spins so the click visibly registered.
   */
  stopPending?: boolean
  disabled?: boolean
  submitOnEnter?: boolean
  sendKeyMode?: ComposerSendKeyMode
  /**
   * Submitted prompts for this conversation in chronological order (oldest →
   * newest). When provided, Shift+ArrowUp / Shift+ArrowDown browse this history
   * shell-style: Shift+Up loads progressively older prompts (first press loads
   * the most recent), Shift+Down moves back toward newer ones and, past the
   * newest, restores the in-progress draft the user had typed before browsing.
   */
  promptHistory?: string[]
  minRows?: number
  maxRows?: number
  /**
   * Called when the user sends. Return `false` to REJECT the submission: the
   * composer then keeps the typed text and the attachments exactly as they were.
   * Returning anything else (including `undefined`) counts as accepted and the
   * composer clears itself, which is the historical behavior every fire-and-forget
   * consumer relies on.
   *
   * The reject channel exists because a consumer that validates *inside* onSubmit
   * (design canvas: "尚未选择模型") used to lose the user's text — the composer
   * cleared unconditionally after the handler had already bailed out.
   */
  onSubmit?: (payload: AgentInputComposerSubmitPayload) => boolean | void
  /**
   * 允许在未选择模型时提交本地控制命令（例如 `/model` 切换模型命令本身），
   * 普通消息在未选定模型时一律禁用发送按钮与快捷键提交。
   */
  allowSubmitWithoutModel?: (value: string) => boolean
  onStop?: () => void
  onAttach?: () => void
  labels?: Partial<AgentInputComposerLabels>
  /** 统一长按拖拽投递到本输入框表面（严丝合缝贴合 agent-input-composer-surface 边缘与圆角）的目标 ID。 */
  composerDropId?: string
  /** 当前输入框归属的会话 ID（供外围插件如 builtin.acp 经缝识别当前会话运行时与轨道状态）。 */
  conversationId?: string
  className?: string
  textareaClassName?: string
  toolbarClassName?: string
}

export type {
  AgentInputPendingSettings,
  AgentInputOption,
  AgentInputChip,
  AgentInputContextUsage,
  AgentInputContextSegment,
  AgentInputQuota,
  AgentInputComposerLabels,
  AgentInputAttachment,
  AgentInputAttachmentUpload,
  AgentInputComposerSubmitPayload,
  AgentInputComposerProps,
  PromptCommandItem,
  PromptCommandProviders,
}
