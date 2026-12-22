import { AtSignIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { cn } from "@vantaloom/ui/lib/utils"
import { CONVERSATION_EVENTS } from "../../modules/conversation/extension-points"
import { useWorkbenchDragSnapshot } from "@vantaloom/plugin-sdk/plugins/drag-drop/api"
import type { DropTargetEntry } from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"
import { t, useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { isPointInRect } from "@vantaloom/plugin-sdk/shared/workbench-drag"

import {
  COMPOSER_DROP_ATTR,
  COMPOSER_DROP_TARGET_ID,
  type ComposerDropData,
  isComposerDropHit,
} from "../../modules/composer/extension-points"
import { NS } from "../i18n"

export function composerDropTarget(ctx: Context): DropTargetEntry<ComposerDropData> {
  return {
    id: COMPOSER_DROP_TARGET_ID,
    order: 10,
    accepts: (item) => Boolean(item.composerToken),
    hitTest: (clientX, clientY) => {
      if (typeof document === "undefined") return null
      const composers = document.querySelectorAll<HTMLElement>(`[${COMPOSER_DROP_ATTR}]`)
      for (let i = composers.length - 1; i >= 0; i--) {
        const el = composers[i]!
        const rect = el.getBoundingClientRect()
        if (rect.width < 24 || rect.height < 16) continue
        const style = window.getComputedStyle(el)
        if (style.visibility === "hidden" || style.pointerEvents === "none") continue
        if (el.closest("[inert]")) continue
        if (isPointInRect(clientX, clientY, rect, 2, 4)) {
          const composerId = el.getAttribute(COMPOSER_DROP_ATTR) ?? ""
          if (composerId) {
            return {
              key: `composer:${composerId}`,
              data: { composerId },
              ghost: { kind: "accept" },
            }
          }
        }
      }
      return null
    },
    drop: (item, data) => {
      if (item.composerToken) {
        ctx.emit(CONVERSATION_EVENTS.insertIntoComposer, data.composerId, item.composerToken)
      }
    },
    badge: () => ({
      icon: <AtSignIcon className="size-3.5" />,
      label: t(NS, "drop.badgeInsertToken"),
    }),
  }
}

export function ComposerSurfaceDropOverlay({
  composerDropId,
}: {
  composerDropId: string
}) {
  const _t = useT(NS)
  const snap = useWorkbenchDragSnapshot()
  if (!snap.active || !snap.item?.composerToken) return null
  const isOver = isComposerDropHit(snap.hit, composerDropId)

  return (
    <div
      aria-hidden
      className={cn(
        "pointer-events-none absolute inset-0 z-30 rounded-2xl transition-[border-color,background-color] duration-150",
        isOver
          ? "border-2 border-info bg-info/[0.06]"
          : "border-2 border-dashed border-info/40"
      )}
    >
      {isOver ? (
        <div className="absolute bottom-full left-1/2 mb-2 flex max-w-[92%] -translate-x-1/2 items-center gap-1.5 rounded-full border border-info/50 bg-popover px-3 py-1 text-label font-medium text-info-ink shadow-float">
          <AtSignIcon className="size-3.5 shrink-0" />
          <span className="truncate">
            {_t("drop.insertToken", { title: snap.item.title })}
          </span>
        </div>
      ) : null}
    </div>
  )
}
