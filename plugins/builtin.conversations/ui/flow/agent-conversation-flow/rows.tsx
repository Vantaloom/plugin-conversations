// Barrel for the rows/ module family (纯平移拆分自原 3100 行单文件)。对外公开
// 符号与拆分前完全一致：外部 import 路径
// "@/components/conversation/flow/agent-conversation-flow/rows" 零变化。
// 目录内各文件之间的相互 import 走 rows/* 子路径，不经过本 barrel。
export { MeasuredConversationEvent } from "./rows/measured"
export { ConversationEvent } from "./rows/dispatcher"
