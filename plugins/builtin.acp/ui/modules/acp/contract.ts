// acp 的纯公开面（D 回审 F5）：只有纯类型与纯函数，不引 React / 组件 / 运行时内核——别的插件与 node 单测都能直接加载
// （api.ts 带界面件，单测加载不了）。门禁：scripts/check-plugin-boundaries.mjs 的 contract 规则。

export type { AcpRuntimeOverride, AcpTrackMode, AgentRuntime, ConversationLaunchSnapshot } from "./api"
export {
  computeConnectionPoolKey,
  conversationRuntimeId,
  parseConversationLaunchSnapshot,
  resolveRuntimeDefaultTrackMode,
  serializeConversationLaunchSnapshot,
} from "../../host/launch-snapshot"
