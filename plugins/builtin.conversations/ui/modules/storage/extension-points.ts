// 「设置 → 存储」页对插件开放的扩展点。
//
// 插槽（Slot）：ctx.ui.contributeSlot(id, { id, order, render }) 往页面固定位置加一段界面。id 一律从这里引用。

export const STORAGE_SLOTS = {
  /**
   * 存储页上、占用总览下面的设置卡片（与腾空间有关的设置，例如临时会话的清理天数，L65）。用 SettingsCard。context: void
   */
  cards: "storage.page.cards",
} as const
