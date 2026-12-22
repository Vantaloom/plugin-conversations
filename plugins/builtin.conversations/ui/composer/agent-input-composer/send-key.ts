// ── 输入框「发送 / 换行」键位 ──────────────────────────────────────────────
//
// 默认 "enter"，即一直以来的行为：Enter 发送、Shift+Enter 换行。这条键位在聊天
// 类应用里是主流，但在**要写长内容**的场景里是主流里的少数派——习惯了
// IDE/邮件客户端/部分 IM 的用户每敲一次换行就误发一条消息，而误发是不可撤销的
// （消息已经进了转录、agent 可能已经开跑）。所以它是一个显式选项，不是一个值。
//
// 三档覆盖实际存在的三种肌肉记忆：
//   enter       Enter 发送 / Shift+Enter 换行      （默认，聊天类）
//   mod-enter   Ctrl(⌘)+Enter 发送 / Enter 换行    （IDE、邮件客户端）
//   shift-enter Shift+Enter 发送 / Enter 换行      （部分 IM 的「反着来」）
//
// 选的是哪一档存在后端的通用设置里（工作台 core.settings），由输入框的调用方按 prop 传进来；这里不存任何东西（L73）。

export type ComposerSendKeyMode = "enter" | "mod-enter" | "shift-enter"

/**
 * 这次 Enter 是「发送」还是「换行」。**只认 Enter 键**，别的键一律 false。
 *
 * 三档都显式拒绝 alt——Alt+Enter 在各家里另有含义，绝不能被当成发送吞掉；
 * 同理每一档都排掉了不属于自己的修饰键，免得「Ctrl+Shift+Enter」这种组合在
 * 两档下都成立。IME 组词期（isComposing）由调用方守卫：那一下 Enter 是在选词，
 * 不是在发消息。
 */
export function isComposerSubmitKey(
  mode: ComposerSendKeyMode,
  event: {
    key: string
    shiftKey: boolean
    ctrlKey: boolean
    metaKey: boolean
    altKey: boolean
  }
): boolean {
  if (event.key !== "Enter" || event.altKey) return false
  switch (mode) {
    case "mod-enter":
      return (event.ctrlKey || event.metaKey) && !event.shiftKey
    case "shift-enter":
      return event.shiftKey && !event.ctrlKey && !event.metaKey
    case "enter":
    default:
      return !event.shiftKey && !event.ctrlKey && !event.metaKey
  }
}

/** 键位的人类可读名（设置页选项 + 发送键 tooltip 共用一处）。 */
export const COMPOSER_SEND_KEY_LABELS: Record<
  ComposerSendKeyMode,
  { label: string; hint: string }
> = {
  enter: { label: "Enter 发送", hint: "Enter 发送 · Shift+Enter 换行" },
  "mod-enter": {
    label: "Ctrl+Enter 发送",
    hint: "Ctrl/⌘+Enter 发送 · Enter 换行",
  },
  "shift-enter": {
    label: "Shift+Enter 发送",
    hint: "Shift+Enter 发送 · Enter 换行",
  },
}
