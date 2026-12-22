import * as React from "react"
import { CheckIcon, LockIcon } from "lucide-react"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"

import type { AgentConversationFlowEvent } from "../types"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../../i18n"

// ── 编辑模式下的一段（#155）──────────────────────────────────────────────────
//
// 行组件是 memo 的、按 props 浅比较；编辑动作走这个 context（值经 ref 保持稳定），
// 选中 / 已改写这些会变的状态才作为布尔 props 传进行里——勾一段只重渲染那一段。

export type FlowContextEditActions = {
  select: (eventId: string, mode: "toggle" | "range") => void
  requestEdit: (event: AgentConversationFlowEvent) => void
}

export const FlowContextEditContext = React.createContext<FlowContextEditActions | null>(null)

/** 点在这些元素上不算「点这一段」（勾选框自己处理；链接 / 输入照常）。 */
function isOwnControl(target: EventTarget | null): boolean {
  return target instanceof Element && Boolean(target.closest("[data-ctx-seg-control]"))
}

export function ContextEditSegment({
  event,
  selected,
  edited,
  selectable,
  editable,
  exiting,
  children,
}: {
  event: AgentConversationFlowEvent
  selected: boolean
  edited: boolean
  selectable: boolean
  editable: boolean
  exiting: boolean
  children: React.ReactNode
}) {
  const _t = useT(NS)
  const actions = React.useContext(FlowContextEditContext)

  return (
    <div
      className="vtl-ctx-seg group/seg"
      data-flow-event-id={event.id}
      data-selected={selected ? "true" : undefined}
      data-edited={edited ? "true" : undefined}
      data-selectable={selectable ? "true" : undefined}
      data-editable={editable ? "true" : undefined}
      data-exiting={exiting ? "true" : undefined}
      // 编辑模式里点一段 = 选这一段（行内的展开 / 链接 / 按钮一概不响应）。正在选字
      // 时不算点选，免得拖选一段文字顺手把它勾上。
      onClickCapture={(clickEvent) => {
        if (isOwnControl(clickEvent.target)) return
        clickEvent.preventDefault()
        clickEvent.stopPropagation()
        if (!selectable || exiting) return
        const modified = clickEvent.shiftKey || clickEvent.ctrlKey || clickEvent.metaKey
        // 不带修饰键时，选着字不算点选（拖选一段文字不该顺手把它勾上）。带修饰键的
        // 点击本来就会让浏览器扩选文字（Shift），那不是用户在选字。
        if (!modified && window.getSelection()?.toString().trim()) return
        if (modified) window.getSelection()?.removeAllRanges()
        actions?.select(event.id, clickEvent.shiftKey ? "range" : "toggle")
      }}
      // Shift / Ctrl 按下时浏览器会去扩选文字：拦掉，这里的修饰键是给多选用的。
      onMouseDownCapture={(mouseEvent) => {
        if (mouseEvent.shiftKey || mouseEvent.ctrlKey || mouseEvent.metaKey) mouseEvent.preventDefault()
      }}
      onContextMenu={(menuEvent) => {
        menuEvent.preventDefault()
        if (editable && !exiting) actions?.requestEdit(event)
      }}
    >
      <div className="vtl-ctx-seg-body">{children}</div>
      {editable ? (
        <span aria-hidden className="vtl-ctx-seg-mask">
          <span className="vtl-ctx-seg-hint">
            {_t("ctxEdit.editablePrefix")} {_t("ctxEdit.rightClick")}
          </span>
        </span>
      ) : null}
      {selected || edited ? (
        <span aria-hidden className="vtl-ctx-seg-tag" data-tone={selected ? "delete" : "edit"}>
          {selected ? _t("ctxEdit.willDelete") : _t("ctxEdit.rewritten")}
        </span>
      ) : null}
      <span className="vtl-ctx-seg-control" data-ctx-seg-control="">
        {selectable ? (
          <Hint label={selected ? _t("ctxEdit.deselect") : _t("ctxEdit.deleteFromCtx")} shortcut={selected ? undefined : "Shift"} side="top">
            <button
              type="button"
              role="checkbox"
              aria-checked={selected}
              aria-label={selected ? _t("ctxEdit.deselectBlock") : _t("ctxEdit.selectBlock")}
              disabled={exiting}
              onClick={(clickEvent) => {
                clickEvent.preventDefault()
                clickEvent.stopPropagation()
                actions?.select(event.id, clickEvent.shiftKey ? "range" : "toggle")
              }}
              className="vtl-ctx-seg-check"
              data-checked={selected ? "true" : undefined}
            >
              {selected ? <CheckIcon className="size-3 animate-in zoom-in-50 duration-150 ease-spring" /> : null}
            </button>
          </Hint>
        ) : (
          <Hint label={_t("ctxEdit.userMsgHint")} side="top">
            <span className="vtl-ctx-seg-lock">
              <LockIcon className="size-3" />
            </span>
          </Hint>
        )}
      </span>
    </div>
  )
}

