// 最近一次输入是键盘还是指针：键盘打开面板、在面板里走着时，焦点在面板里就不因为指针移开而收。
// 不只靠 :focus-visible——程序把焦点挪进面板（键盘打开后焦点进第一条）时浏览器不一定给它记成键盘焦点。
// 按下键记「键盘」，按下指针记「指针」；指针只是移动不改。

export type InputModality = "keyboard" | "pointer"

export class InputModalityTracker {
  last: InputModality = "pointer"
  noteKey(): void {
    this.last = "keyboard"
  }
  notePointerDown(): void {
    this.last = "pointer"
  }
}

/** 焦点挽留面板：焦点在面板里，并且是键盘焦点（浏览器认的 :focus-visible，或最近一次输入是键盘）。 */
export function focusHoldsPanel(focusInside: boolean, focusVisible: boolean, last: InputModality): boolean {
  return focusInside && (focusVisible || last === "keyboard")
}

let shared: InputModalityTracker | null = null

/** 全页共用一份，第一次取时挂上监听（打开面板的那次按键发生在面板的监听挂上之前，所以要一直在听）。 */
export function inputModality(): InputModalityTracker {
  if (shared) return shared
  const tracker = new InputModalityTracker()
  shared = tracker
  if (typeof document !== "undefined") {
    document.addEventListener("keydown", () => tracker.noteKey(), true)
    document.addEventListener("pointerdown", () => tracker.notePointerDown(), true)
  }
  return tracker
}
