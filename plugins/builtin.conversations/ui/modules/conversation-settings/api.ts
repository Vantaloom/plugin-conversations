/** 页的积木（框架的「会话概览」与插件登记的页共用）。 */
export {
  ConversationSettingsCard,
  ConversationSettingsRow,
  formatConversationSettingsTime,
} from "../../settings/settings-cards"

/** 内置的「会话概览」，或 CONVERSATION_SETTINGS_PAGES 登记的页的 id。 */
export type ConversationSettingsSectionId = "overview" | (string & {})
