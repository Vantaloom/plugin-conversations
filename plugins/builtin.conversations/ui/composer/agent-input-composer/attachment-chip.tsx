import {
  CopyIcon,
  FileTextIcon,
  FolderIcon,
  LayersIcon,
  RotateCwIcon,
  Trash2Icon,
  TriangleAlertIcon,
  XIcon,
} from "lucide-react"
import * as React from "react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { formatAttachmentBytes } from "./helpers"
import { ImageLightbox } from "@vantaloom/plugin-sdk/shared/media/image-lightbox"
import type { AgentInputAttachment } from "./types"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

// A small square chip for a pasted attachment: image preview or file-extension
// badge, with a hover-reveal remove button. A dragged workspace card renders as
// a WIDER chip (title + card icon + "卡片" tag) instead of the square.
// 带 label 的附件左下角显示 pic_1/file_1 角标（与正文 [pic_1] token 对应）；
// 图片 chip 点击看大图。
function AgentInputAttachmentChip({
  attachment,
  removeLabel,
  onRemove,
  onRetry,
}: {
  attachment: AgentInputAttachment
  removeLabel: string
  onRemove: () => void
  /** 上传失败时的「重试」（宿主没接就不出这个按钮）。 */
  onRetry?: () => void
}) {
  const _t = useT(NS)
  // 灯箱第一次点开才挂（null），之后一直挂着放得完退场动画；图片从这个缩略图长出来。
  const [lightbox, setLightbox] = React.useState<boolean | null>(null)
  const chipRef = React.useRef<HTMLDivElement>(null)
  const copyTarget = attachment.path ?? attachment.name
  const copyLabel = attachment.path ? _t("attachment.copyPath") : _t("attachment.copyName")
  const wrapMenu = (chip: React.ReactNode, hintLabel: string, retry?: boolean) => (
    <ContextMenu>
      <Hint label={hintLabel} side="top">
        <ContextMenuTrigger asChild>{chip}</ContextMenuTrigger>
      </Hint>
      <ContextMenuContent className="min-w-44">
        {retry && onRetry ? (
          <ContextMenuItem onSelect={onRetry}>
            <RotateCwIcon />
            {_t("attachment.retryUpload")}</ContextMenuItem>
        ) : null}
        {copyTarget ? (
          <ContextMenuItem
            onSelect={() => {
              void copyTextToClipboard(copyTarget).then((ok) => {
                if (ok) toast.success(attachment.path ? _t("attachment.copiedPath") : _t("attachment.copiedName"))
                else toast.error(_t("attachment.copyFailed"))
              })
            }}
          >
            <CopyIcon />
            {copyLabel}
          </ContextMenuItem>
        ) : null}
        <ContextMenuSeparator />
        <ContextMenuItem variant="destructive" onSelect={onRemove}>
          <Trash2Icon />
          {removeLabel}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  )
  if (attachment.kind === "card") {
    return wrapMenu(
      <div
        data-slot="agent-input-attachment"
        data-attachment-kind="card"
        className="group/att relative flex h-10 min-w-0 max-w-56 shrink-0 items-center gap-2 overflow-hidden rounded-md border border-border bg-muted/40 pl-2 pr-6"
      >
        <LayersIcon className="size-4 shrink-0 text-muted-foreground" />
        <span className="flex min-w-0 flex-col leading-tight">
          <span className="truncate text-xs font-medium text-foreground">
            {attachment.name}
          </span>
          <span className="truncate text-micro text-muted-foreground">
            {attachment.label ? _t("attachment.cardLabeled", { label: attachment.label }) : _t("attachment.card")}
          </span>
        </span>
        <Hint label={removeLabel} side="top">
          <button
            type="button"
            aria-label={removeLabel}
            onClick={onRemove}
            className="absolute right-0.5 top-0.5 grid size-4 place-items-center rounded-full bg-background/85 text-muted-foreground opacity-0 shadow-sm transition-opacity hover:text-foreground focus-visible:opacity-100 group-hover/att:opacity-100"
          >
            <XIcon className="size-3" />
          </button>
        </Hint>
      </div>,
      attachment.name
    )
  }

  if (attachment.kind === "workspace") {
    const isFolder =
      attachment.mimeType === "workspace/folder" ||
      (attachment.fileCount ?? 1) > 1 ||
      (!attachment.ext && !attachment.uploadId && !attachment.upload && !attachment.downloadName &&
        attachment.mimeType !== "workspace/file")
    const upload = attachment.upload
    const failed = upload?.state === "failed"
    const percent =
      upload && upload.total > 0
        ? Math.min(100, Math.floor((upload.loaded / upload.total) * 100))
        : 0
    const size =
      attachment.totalBytes ?? attachment.size ?? upload?.total ?? 0
    const detail = failed
      ? _t("attachment.uploadFailed")
      : upload?.state === "uploading"
        ? _t("attachment.uploadingPercent", { percent })
        : upload?.state === "queued"
          ? _t("attachment.uploadQueued")
          : attachment.uploadId && !attachment.path
            ? _t("attachment.uploadedSize", { size: formatAttachmentBytes(size) })
            : (attachment.fileCount ?? 1) > 1
              ? _t("attachment.draftCount", { count: attachment.fileCount ?? 1 })
              : _t("attachment.inDraft")
    return wrapMenu(
      <div
        data-slot="agent-input-attachment"
        data-attachment-kind="workspace"
        data-upload-state={upload?.state}
        className={cn(
          "group/att relative flex h-10 min-w-0 max-w-56 shrink-0 items-center gap-2 overflow-hidden rounded-md border bg-muted/40 pl-2",
          failed ? "border-destructive/50 pr-11" : "border-border pr-6"
        )}
      >
        {failed ? (
          <TriangleAlertIcon className="size-4 shrink-0 text-destructive" />
        ) : isFolder ? (
          <FolderIcon className="size-4 shrink-0 text-muted-foreground" />
        ) : (
          <FileTextIcon className="size-4 shrink-0 text-muted-foreground" />
        )}
        <span className="flex min-w-0 flex-col leading-tight">
          <span className="truncate text-xs font-medium text-foreground">
            {attachment.name}
          </span>
          <span
            className={cn(
              "truncate text-micro tabular-nums",
              failed ? "text-destructive" : "text-muted-foreground"
            )}
          >
            {attachment.label ? `${detail} · ${attachment.label}` : detail}
          </span>
        </span>
        {upload && !failed ? (
          // 传输进度：底边一条细条。等待上传时是空轨道。
          <span
            aria-hidden
            className="pointer-events-none absolute inset-x-0 bottom-0 h-0.5 bg-border/70"
          >
            <span
              className="block h-full bg-primary transition-[width] duration-150 ease-out"
              style={{ width: `${percent}%` }}
            />
          </span>
        ) : null}
        {failed && onRetry ? (
          <Hint label={_t("attachment.retryUpload")} side="top">
            <button
              type="button"
              aria-label={_t("attachment.retryUpload")}
              onClick={onRetry}
              className="absolute right-5 top-1/2 grid size-5 -translate-y-1/2 place-items-center rounded-full text-destructive transition-colors hover:bg-destructive/10"
            >
              <RotateCwIcon className="size-3.5" />
            </button>
          </Hint>
        ) : null}
        <Hint label={removeLabel} side="top">
          <button
            type="button"
            aria-label={removeLabel}
            onClick={onRemove}
            className={cn(
              "absolute grid place-items-center rounded-full text-muted-foreground transition-opacity hover:text-foreground focus-visible:opacity-100",
              failed
                ? "right-0.5 top-1/2 size-5 -translate-y-1/2 opacity-100 hover:bg-muted"
                : "right-0.5 top-0.5 size-4 bg-background/85 opacity-0 shadow-sm group-hover/att:opacity-100"
            )}
          >
            <XIcon className="size-3" />
          </button>
        </Hint>
      </div>,
      failed && upload?.error ? _t("attachment.uploadFailedDetail", { error: upload.error }) : (attachment.path ?? attachment.name),
      failed
    )
  }

  const isImage = attachment.kind === "image" && Boolean(attachment.dataUrl)
  const chip = wrapMenu(
    <div
      ref={chipRef}
      data-slot="agent-input-attachment"
      className={`group/att relative size-14 shrink-0 overflow-hidden rounded-md border border-border bg-muted/40${isImage ? " cursor-zoom-in" : ""}`}
      onClick={isImage ? () => setLightbox(true) : undefined}
    >
      {isImage && attachment.dataUrl ? (
        <img
          src={attachment.dataUrl}
          alt={attachment.name}
          className="size-full object-cover"
        />
      ) : (
        <div className="flex size-full flex-col items-center justify-center gap-1 px-1 text-center">
          <FileTextIcon className="size-4 text-muted-foreground" />
          <span className="w-full truncate text-micro font-semibold uppercase text-muted-foreground">
            {attachment.ext ? `.${attachment.ext}` : "TXT"}
          </span>
        </div>
      )}
      {attachment.label ? (
        <span className="pointer-events-none absolute bottom-0 left-0 max-w-full truncate rounded-tr-md bg-background/85 px-1 text-[9px] font-medium leading-4 text-muted-foreground">
          {attachment.label}
        </span>
      ) : null}
      <Hint label={removeLabel} side="top">
        <button
          type="button"
          aria-label={removeLabel}
          onClick={(event) => {
            event.stopPropagation()
            onRemove()
          }}
          className="absolute right-0.5 top-0.5 grid size-4 place-items-center rounded-full bg-background/85 text-muted-foreground opacity-0 shadow-sm transition-opacity hover:text-foreground focus-visible:opacity-100 group-hover/att:opacity-100"
        >
          <XIcon className="size-3" />
        </button>
      </Hint>
    </div>,
    attachment.label ? `${attachment.label} · ${attachment.name}` : attachment.name
  )
  return (
    <>
      {chip}
      {lightbox !== null && attachment.dataUrl ? (
        <ImageLightbox
          open={lightbox}
          onOpenChange={setLightbox}
          src={attachment.dataUrl}
          name={attachment.name}
          origin={chipRef}
        />
      ) : null}
    </>
  )
}

export { AgentInputAttachmentChip }
