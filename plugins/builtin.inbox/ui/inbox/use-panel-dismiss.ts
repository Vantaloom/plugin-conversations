// 浮出面板什么时候收（像二级菜单）：
//   · 指针在面板上、在入口按钮上、或正从按钮斜着移向面板（安全区三角，safe-area.ts）→ 不收；在三角里停着不动太久才按离开算；
//   · 别处（一级内侧栏的别的地方、主画布）待了一小会儿 → 收；
//   · 点了面板与按钮以外的地方 → 立刻收；
//   · 键盘在面板里走着（焦点在面板里、是键盘焦点，见 input-modality.ts）或面板里开着的菜单 → 不因为指针收。

import * as React from "react"

import { focusHoldsPanel, inputModality } from "./input-modality"
import { type Point, pointInRect, pointInTriangle, safeTriangle } from "./safe-area"

/** 离开后多久收（ms）。 */
const LEAVE_DELAY = 160
/** 在安全区里停着不动多久按离开算（ms）。 */
const REST_DELAY = 400

const OPEN_POPUP =
  "[role='menu'][data-state='open'], [role='listbox'][data-state='open'], [role='dialog'][data-state='open'], [role='alertdialog'][data-state='open']"

export function usePanelDismiss({
  open,
  panelRef,
  getTrigger,
  onDismiss,
}: {
  open: boolean
  panelRef: React.RefObject<HTMLElement | null>
  getTrigger: () => HTMLElement | null
  onDismiss: () => void
}): void {
  const dismissRef = React.useRef(onDismiss)
  React.useEffect(() => {
    dismissRef.current = onDismiss
  }, [onDismiss])
  // 面板关着也要在听：打开面板的那次按键发生在下面的监听挂上之前。
  React.useEffect(() => {
    inputModality()
  }, [])

  React.useEffect(() => {
    if (!open) return
    // 一开始当作从按钮出发（多半刚点了它）：离开点取按钮中心，指针一动就按实际位置判。
    const trigger = getTrigger()
    const tr = trigger?.getBoundingClientRect()
    let exit: Point | null = tr ? { x: tr.left + tr.width / 2, y: tr.top + tr.height / 2 } : null
    let leaveTimer: ReturnType<typeof setTimeout> | undefined
    let restTimer: ReturnType<typeof setTimeout> | undefined

    const clear = () => {
      if (leaveTimer !== undefined) clearTimeout(leaveTimer)
      if (restTimer !== undefined) clearTimeout(restTimer)
      leaveTimer = restTimer = undefined
    }
    const held = () => {
      const focused = document.activeElement
      const inside = focused instanceof HTMLElement && Boolean(panelRef.current?.contains(focused))
      if (focusHoldsPanel(inside, inside && (focused as HTMLElement).matches(":focus-visible"), inputModality().last)) return true
      return Boolean(panelRef.current?.querySelector(OPEN_POPUP))
    }
    const dismissLater = (delay: number) => {
      if (leaveTimer !== undefined) return
      leaveTimer = setTimeout(() => {
        leaveTimer = undefined
        if (held()) return
        dismissRef.current()
      }, delay)
    }

    const onMove = (event: PointerEvent) => {
      if (event.pointerType === "touch") return
      const p = { x: event.clientX, y: event.clientY }
      const target = event.target instanceof Element ? event.target : null
      const panel = panelRef.current
      const panelRect = panel?.getBoundingClientRect()
      const btn = getTrigger()
      const onTrigger = Boolean(btn && target && btn.contains(target))
      const onPanel = Boolean((panel && target && panel.contains(target)) || (panelRect && pointInRect(p, panelRect)))
      if (onTrigger || onPanel || target?.closest(OPEN_POPUP)) {
        clear()
        exit = onTrigger ? p : null
        return
      }
      if (exit && panelRect && pointInTriangle(p, safeTriangle(exit, panelRect))) {
        if (leaveTimer !== undefined) {
          clearTimeout(leaveTimer)
          leaveTimer = undefined
        }
        if (restTimer !== undefined) clearTimeout(restTimer)
        restTimer = setTimeout(() => {
          restTimer = undefined
          exit = null
          dismissLater(0)
        }, REST_DELAY)
        return
      }
      exit = null
      if (restTimer !== undefined) {
        clearTimeout(restTimer)
        restTimer = undefined
      }
      dismissLater(LEAVE_DELAY)
    }
    const onDown = (event: PointerEvent) => {
      const target = event.target instanceof Element ? event.target : null
      if (!target) return
      if (panelRef.current?.contains(target) || getTrigger()?.contains(target) || target.closest(OPEN_POPUP)) return
      clear()
      dismissRef.current()
    }

    document.addEventListener("pointermove", onMove, true)
    document.addEventListener("pointerdown", onDown, true)
    return () => {
      clear()
      document.removeEventListener("pointermove", onMove, true)
      document.removeEventListener("pointerdown", onDown, true)
    }
  }, [open, panelRef, getTrigger])
}
