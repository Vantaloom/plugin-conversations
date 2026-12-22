// 会话与工程面板对外的公开面。缝 / 插槽 / 贡献列表的 id 在 extension-points.ts。

/** 会话所属智能体的图标本身（不带提示与外框，className 定大小）：侧栏会话行同一个图标（L55 回复里的会话链接用它）。 */
export { ConversationAgentGlyph } from "../../list/status-indicators"

/** 智能体的小图标（2×2 四个圆）。 */
export { AgentsGlyph } from "../../list/glyphs"

/** 打开一个会话，和在侧栏「会话」里点它一模一样（Fork 还在复制的不开、标成已读、跳到会话路由）。 */
export { openConversation, type OpenableConversation } from "../../list/open-conversation"

/** 「新建对话」那种加号菜单（哪台机器 ▸ 哪个 agent 运行时）：新建自定义智能体也用它。 */
export {
  NewConversationButton,
  NewConversationContextSubMenu,
  type NewConversationMenuPrimitives,
  useNewConversationMenuPrimitives,
} from "../../list/new-conversation"
