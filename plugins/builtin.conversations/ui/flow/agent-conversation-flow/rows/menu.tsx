import * as React from "react"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"

import { FileTextIcon, LayersIcon } from "lucide-react"

import { ContextMenuItem, ContextMenuSeparator } from "@vantaloom/ui/components/context-menu"
import { activatableProps } from "@vantaloom/ui/lib/activatable"
import { cn } from "@vantaloom/ui/lib/utils"

import { ImageLightbox } from "@vantaloom/plugin-sdk/shared/media/image-lightbox"
import type {
  AgentConversationFlowAttachment,
  AgentConversationFlowEvent,
  AgentConversationFlowRowActions,
  AgentDeliverableContext,
} from "../types"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../../i18n"

/** 宿主给的「这一行该多出哪些项」；不给 = 行的右键菜单只有自己那几项。 */
const FlowRowActionsContext = React.createContext<AgentConversationFlowRowActions | null>(null)

/** 接在一行自己的右键菜单后面：宿主登记的附加项（同组挨着，组之间、与前面的项之间各一道分隔线）。 */
function FlowRowActionItems({ event }: { event: AgentConversationFlowEvent }) {
  const actions = React.useContext(FlowRowActionsContext)
  if (!actions) return null
  // 菜单内容是打开那一刻才挂上的，这时读到的就是右键时的选区。
  const selection = typeof window === "undefined" ? "" : (window.getSelection()?.toString() ?? "")
  const entries = actions(event, selection)
  if (entries.length === 0) return null
  return (
    <>
      {entries.map((entry, index) => (
        <React.Fragment key={entry.id}>
          {index === 0 || entries[index - 1]!.group !== entry.group ? <ContextMenuSeparator /> : null}
          <ContextMenuItem disabled={entry.disabled} onSelect={entry.onSelect}>
            {entry.icon ? <entry.icon /> : null}
            {entry.label}
          </ContextMenuItem>
        </React.Fragment>
      ))}
    </>
  )
}

// A preview chip for an attachment shown under a user message — the same
// square look as the composer chips (image thumbnail / file-extension badge),
// so the history faithfully reflects what was sent. Images click-to-zoom;
// labelled attachments show their pic_N/file_N badge (对应正文 token)。
/**
 * 图片附件的可取地址：老事件带 data URL；#67 起只带保管库地址，经宿主的
 * resolveImageSrc 解析成会话作用域的读取 URL。都没有时返回 undefined。
 */
function attachmentImageSrc(
  attachment: Pick<AgentConversationFlowAttachment, "url" | "ref">,
  deliverable?: AgentDeliverableContext
): string | undefined {
  if (attachment.url) return attachment.url
  if (attachment.ref) return deliverable?.resolveImageSrc?.(attachment.ref)
  return undefined
}

function UserAttachmentChip({
  attachment,
  deliverable,
}: {
  attachment: AgentConversationFlowAttachment
  deliverable?: AgentDeliverableContext
}) {
  const _t = useT(NS)
  // 灯箱第一次点开才挂（null），之后一直挂着放得完退场动画；图片从这个缩略图长出来。
  const [lightbox, setLightbox] = React.useState<boolean | null>(null)
  const chipRef = React.useRef<HTMLDivElement>(null)
  // 原图取不到了（终端收的文件 7 天后清掉、机器离线）：退回文件图标，不留一个破图。
  const [broken, setBroken] = React.useState(false)
  const syncSrc = attachmentImageSrc(attachment, deliverable)
  const [loadedSrc, setLoadedSrc] = React.useState<string | undefined>(undefined)
  const ref = attachment.ref
  const loadImageSrc = deliverable?.loadImageSrc
  React.useEffect(() => {
    if (syncSrc || attachment.kind !== "image" || !ref || !loadImageSrc) return
    let disposed = false
    loadImageSrc(ref)
      .then((url) => !disposed && setLoadedSrc(url))
      .catch(() => !disposed && setBroken(true))
    return () => {
      disposed = true
    }
  }, [syncSrc, attachment.kind, ref, loadImageSrc])
  const src = broken ? undefined : (syncSrc ?? loadedSrc)
  if (attachment.kind === "card") {
    return (
      <Hint label={attachment.name} side="top">
        <div className="flex h-10 max-w-56 min-w-0 shrink-0 items-center gap-2 overflow-hidden rounded-md border border-border bg-muted/40 px-2">
          <LayersIcon className="size-4 shrink-0 text-muted-foreground" />
          <span className="flex min-w-0 flex-col leading-tight">
            <span className="truncate text-xs font-medium text-foreground">
              {attachment.name}
            </span>
            <span className="truncate text-micro text-muted-foreground">
              {attachment.label
                ? _t("attachment.cardLabeled", { label: attachment.label })
                : attachment.cardKind
                  ? _t("attachment.cardLabeled", { label: attachment.cardKind })
                  : _t("attachment.card")}
            </span>
          </span>
        </div>
      </Hint>
    )
  }

  const isImage = attachment.kind === "image" && Boolean(src)
  // note 只在后端处理出岔子时才有（如超限未发送）。让它同时改边框与悬停提示——
  // 附件被丢掉却显示成一枚一切正常的 chip 正是要修的静默失败。
  const failed = Boolean(attachment.note)
  const baseTitle = attachment.label
    ? `${attachment.label} · ${attachment.name}`
    : attachment.name
  return (
    <>
      <Hint label={failed ? `${baseTitle} — ${attachment.note}` : baseTitle} side="top">
        <div
          ref={chipRef}
          {...(isImage ? activatableProps : undefined)}
          className={cn(
            "relative size-14 shrink-0 overflow-hidden rounded-md border border-border bg-muted/40",
            isImage && "cursor-zoom-in",
            failed && "border-warning/70"
          )}
          onClick={isImage ? () => setLightbox(true) : undefined}
        >
          {isImage && src ? (
            <img
              src={src}
              alt={attachment.name}
              className="size-full object-cover"
              onError={() => setBroken(true)}
            />
          ) : (
            <div className="flex size-full flex-col items-center justify-center gap-1 px-1 text-center">
              <FileTextIcon className="size-4 text-muted-foreground" />
              <span className="w-full truncate text-micro font-semibold text-muted-foreground uppercase">
                {attachment.ext ? `.${attachment.ext}` : "FILE"}
              </span>
            </div>
          )}
          {attachment.label ? (
            <span className="pointer-events-none absolute bottom-0 left-0 max-w-full truncate rounded-tr-md bg-background/85 px-1 text-[9px] leading-4 font-medium text-muted-foreground">
              {attachment.label}
            </span>
          ) : null}
          {failed ? (
            <span className="pointer-events-none absolute top-0 right-0 flex size-4 items-center justify-center rounded-bl-md bg-warning/90 text-micro leading-none font-bold text-white">
              !
            </span>
          ) : null}
        </div>
      </Hint>
      {/* 灯箱放在缩略图旁边而不是里面：门户里的点击在 React 树上会冒泡回缩略图的 onClick，关了又被打开（L70 C2）。 */}
      {lightbox !== null && src ? (
        <ImageLightbox open={lightbox} onOpenChange={setLightbox} src={src} name={attachment.name} origin={chipRef} />
      ) : null}
    </>
  )
}

export {
  attachmentImageSrc,
  FlowRowActionItems,
  FlowRowActionsContext,
  UserAttachmentChip,
}
