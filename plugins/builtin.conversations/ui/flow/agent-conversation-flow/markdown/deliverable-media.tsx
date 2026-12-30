import * as React from "react"
import {
  CopyIcon,
  DownloadIcon,
  FolderOpenIcon,
  FolderSearchIcon,
  Globe2Icon,
  ImageOffIcon,
  PanelRightOpenIcon,
  PlayIcon,
  type LucideIcon,
} from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import type {
  AgentDeliverableContext,
  AgentDeliverableOpenRequest,
  FileRef,
} from "../types"
import { FileTypeIcon, FolderTypeIcon } from "@vantaloom/plugin-sdk/shared/file-icons"
import { toast } from "@vantaloom/ui/components/sonner"
import { activatableProps } from "@vantaloom/ui/lib/activatable"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { ImageLightbox } from "@vantaloom/plugin-sdk/shared/media/image-lightbox"
import { VideoPlayer } from "@vantaloom/plugin-sdk/shared/media/video-player"
import {
  PROMPT_TOKEN_CLASS,
  PROMPT_TOKEN_ICON_CLASS,
  PROMPT_TOKEN_NAME_CLASS,
} from "../../../modules/composer/prompt-tokens"

import { NS } from "../../i18n"
import { fileRefDisplay, fileRefName } from "../file-refs"
import { FileMenuActions } from "../file-menu-actions"
import { deliverableFilename, isWebTarget } from "../inline-tokens"

export function DeliverableActionsMenu({
  context,
  request,
  children,
}: {
  context?: AgentDeliverableContext
  request: AgentDeliverableOpenRequest
  children: React.ReactNode
}) {
  const _t = useT(NS)
  const isFile = request.kind === "local-file" || request.kind === "remote-file"
  const items: Array<{ label: string; icon: LucideIcon; run: () => void }> = []
  if (context?.onOpenInSideCard && context.canOpenInSideCard?.(request)) {
    items.push({
      label: _t("action.openInSideCard"),
      icon: PanelRightOpenIcon,
      run: () => context.onOpenInSideCard?.(request),
    })
  }
  if (context?.onDownload && request.kind !== "service") {
    items.push({
      label: _t("action.download"),
      icon: DownloadIcon,
      run: () => context.onDownload?.(request),
    })
  }
  if (context?.canReveal && context.onReveal && isFile) {
    items.push({
      label: _t("action.openInExplorer"),
      icon: FolderOpenIcon,
      run: () => context.onReveal?.(request),
    })
  } else if (!isWebTarget(request.target) && !request.target.toLowerCase().startsWith("data:") && context?.onRevealFileRef) {
    items.push({
      label: _t("action.revealInFiles"),
      icon: FolderSearchIcon,
      run: () => context.onRevealFileRef?.({ path: request.target }),
    })
  }
  if (items.length === 0 && !isFile) {
    return <>{children}</>
  }
  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>{children}</ContextMenuTrigger>
      <ContextMenuContent menuTarget={{ kind: "conversations.deliverable" }}>
        {isFile ? <FileMenuActions path={request.target} /> : null}
        {items.map((item) => (
          <ContextMenuItem key={item.label} onSelect={item.run}>
            <item.icon />
            {item.label}
          </ContextMenuItem>
        ))}
      </ContextMenuContent>
    </ContextMenu>
  )
}

function isDirectBrowserImageSrc(src: string): boolean {
  return /^(?:https?:|data:|blob:)/i.test(src)
}

/**
 * 回复里的图片（L70、L88）：加载完 250ms 淡入；本机 / 工作区 / 智能体原生目录里的图片经 loadImageSrc 异步读出；
 * 点了（或聚焦后回车 / 空格）开灯箱，图片从这里长出来、关的时候缩回来。
 * 加载失败退成交付物 token，前面是「图片坏了」的图标、提示里写明加载失败。
 */
export function DeliverableImage({
  src,
  alt,
  target,
  context,
}: {
  src: string
  alt: string
  target?: string
  context?: AgentDeliverableContext
}) {
  const imageRef = React.useRef<HTMLImageElement>(null)
  const shareTarget = target ?? src
  const loadImageSrc = context?.loadImageSrc
  const direct = isDirectBrowserImageSrc(src) || !loadImageSrc
  const [asyncResolved, setAsyncResolved] = React.useState<{ key: string; url: string } | null>(null)
  const [failed, setFailed] = React.useState(false)
  const [loaded, setLoaded] = React.useState(false)
  // 灯箱第一次点开才挂（null），之后一直挂着放得完退场动画。
  const [lightbox, setLightbox] = React.useState<boolean | null>(null)
  const resetKey = `${src}\n${shareTarget}`
  const [shownKey, setShownKey] = React.useState(resetKey)
  if (resetKey !== shownKey) {
    setShownKey(resetKey)
    setFailed(false)
    setLoaded(false)
  }
  React.useEffect(() => {
    if (direct || !loadImageSrc) return
    let disposed = false
    loadImageSrc(shareTarget)
      .then((url) => {
        if (!disposed) setAsyncResolved({ key: resetKey, url })
      })
      .catch(() => {
        if (!disposed) setFailed(true)
      })
    return () => {
      disposed = true
    }
  }, [direct, loadImageSrc, shareTarget, resetKey])
  const effectiveSrc = direct ? src : asyncResolved?.key === resetKey ? asyncResolved.url : undefined
  // 已经在缓存里的图可能在挂上 onLoad 之前就加载完了：挂上去那一帧补看一眼。
  React.useLayoutEffect(() => {
    if (!effectiveSrc) return
    const image = imageRef.current
    if (image?.complete && image.naturalWidth > 0) setLoaded(true)
  }, [effectiveSrc])
  const name = alt || deliverableFilename(shareTarget)
  if (failed) {
    return <DeliverableChip label={name} target={shareTarget} context={context} broken />
  }
  if (!effectiveSrc) {
    return <span className="vtl-agent-deliverable-image" data-loaded={false} aria-hidden />
  }
  return (
    <>
      <DeliverableActionsMenu
        context={context}
        request={{
          target: shareTarget,
          kind: context?.classify?.(shareTarget) ?? "url",
          label: name,
        }}
      >
        <img
          ref={imageRef}
          src={effectiveSrc}
          alt={alt}
          loading="lazy"
          {...activatableProps}
          aria-label={name}
          data-loaded={loaded}
          className="vtl-agent-deliverable-image"
          onLoad={() => setLoaded(true)}
          onClick={() => setLightbox(true)}
          onError={() => setFailed(true)}
        />
      </DeliverableActionsMenu>
      {lightbox !== null ? (
        <ImageLightbox open={lightbox} onOpenChange={setLightbox} src={effectiveSrc} name={name} origin={imageRef} />
      ) : null}
    </>
  )
}

/**
 * 回复里的视频（L70）：先是 16:9 的占位卡（一个字节都不预取，理由见旧版：一屏十几个视频同时抢连接）；点了在**同一个框**里挂
 * 共用的播放器并直接开播——外框大小不变，控件和产物标签页的一样。放不了的照实显示在框里（旧版退成一个普通 chip）。
 * 框的尺寸和 row-layout/markdown-layout.ts 的 inlineVideoHeight 一一对应。
 */
export function DeliverableVideo({
  src,
  label,
  target,
  context,
}: {
  src: string
  label: string
  target?: string
  context?: AgentDeliverableContext
}) {
  const _t = useT(NS)
  const [activated, setActivated] = React.useState(false)
  const [shownSrc, setShownSrc] = React.useState(src)
  if (src !== shownSrc) {
    setShownSrc(src)
    setActivated(false)
  }
  const shareTarget = target ?? src
  const displayName = label || deliverableFilename(shareTarget)
  const request: AgentDeliverableOpenRequest = {
    target: shareTarget,
    kind: context?.classify?.(shareTarget) ?? "url",
    label: displayName,
  }
  if (!activated) {
    return (
      <DeliverableActionsMenu context={context} request={request}>
        <button
          type="button"
          className="vtl-agent-deliverable-video-poster"
          aria-label={_t("media.playVideo", { name: displayName })}
          onClick={() => setActivated(true)}
        >
          <span className="vtl-agent-deliverable-video-play" aria-hidden>
            <PlayIcon />
          </span>
          <span className="vtl-agent-deliverable-video-name">{displayName}</span>
        </button>
      </DeliverableActionsMenu>
    )
  }
  return (
    <DeliverableActionsMenu context={context} request={request}>
      <span className="vtl-agent-deliverable-video-frame vtl-fade-in">
        <VideoPlayer src={src} name={displayName} autoPlay preload="none" download className="absolute inset-0" />
      </span>
    </DeliverableActionsMenu>
  )
}

/** 交付物 / 文件引用 / 产物 token 前面的图标（L68 13a：文件浏览器那套按后缀区分的彩色图标；网页是地球；加载失败的图片是坏图）。 */
type TokenIcon = { kind: "file" | "folder"; name: string } | { kind: "web" } | { kind: "broken" }

function TokenIconView({ icon }: { icon: TokenIcon }) {
  if (icon.kind === "web") return <Globe2Icon className={PROMPT_TOKEN_ICON_CLASS} aria-hidden />
  if (icon.kind === "broken") return <ImageOffIcon className={cn(PROMPT_TOKEN_ICON_CLASS, "text-warning-ink")} aria-hidden />
  if (icon.kind === "folder") return <FolderTypeIcon name={icon.name} className={PROMPT_TOKEN_ICON_CLASS} />
  return <FileTypeIcon name={icon.name} className={PROMPT_TOKEN_ICON_CLASS} />
}

function iconForTarget(target: string, web: boolean): TokenIcon {
  if (web) return { kind: "web" }
  const folder = /[\\/]$/.test(target.split(/[?#]/, 1)[0] ?? target)
  return { kind: folder ? "folder" : "file", name: deliverableFilename(target) }
}

function DeliverableToken({
  label,
  hint,
  icon,
  onOpen,
  ...triggerProps
}: {
  label: string
  hint: string
  icon: TokenIcon
  onOpen?: () => void
  ref?: React.Ref<HTMLSpanElement>
} & Omit<React.HTMLAttributes<HTMLSpanElement>, "onClick" | "onKeyDown">) {
  return (
    <Hint label={hint} side="top">
      <span
        {...triggerProps}
        role={onOpen ? "button" : undefined}
        tabIndex={onOpen ? 0 : undefined}
        className={PROMPT_TOKEN_CLASS}
        data-tone="deliverable"
        data-interactive={onOpen ? "" : undefined}
        onClick={
          onOpen
            ? (event) => {
                event.stopPropagation()
                onOpen()
              }
            : undefined
        }
        onKeyDown={
          onOpen
            ? (event) => {
                if (event.key === "Enter" || event.key === " ") {
                  event.preventDefault()
                  onOpen()
                }
              }
            : undefined
        }
      >
        <IconGluedLabel label={label} className={PROMPT_TOKEN_NAME_CLASS} icon={<TokenIconView icon={icon} />} />
      </span>
    </Hint>
  )
}

/**
 * 图标和名字的第一个字粘成一个不换行的整体（12-16 用户报：图标留在行尾、名字掉到下一行）；名字其余部分照常可折行。
 * row-layout 也是按「首字带着图标宽度」量的，两边一致。
 */
export function IconGluedLabel({ icon, label, className }: { icon: React.ReactNode; label: string; className?: string }) {
  const chars = Array.from(label)
  const first = chars[0] ?? ""
  const rest = chars.slice(1).join("")
  return (
    <>
      <span className="whitespace-nowrap">
        {icon}
        <span className={className}>{first}</span>
      </span>
      {rest ? <span className={className}>{rest}</span> : null}
    </>
  )
}

/**
 * 文件引用 / 产物 token 的右键菜单：「在文件浏览器中定位」（有定位办法时）与「复制路径」（有完整路径时）。
 * hint：顺带包一层提示气泡（套在菜单触发器外面，两边的属性都落到同一个元素上）；子元素自己带提示的（DeliverableToken）不给。
 */
export function RevealMenu({
  onReveal,
  copyPath,
  hint,
  children,
}: {
  onReveal?: () => void
  copyPath?: string
  hint?: string
  children: React.ReactElement
}) {
  const _t = useT(NS)
  if (!onReveal && !copyPath) return hint ? <Hint label={hint} side="top">{children}</Hint> : children
  const trigger = <ContextMenuTrigger asChild>{children}</ContextMenuTrigger>
  return (
    <ContextMenu>
      {hint ? <Hint label={hint} side="top">{trigger}</Hint> : trigger}
      <ContextMenuContent menuTarget={{ kind: "conversations.media" }}>
        <FileMenuActions path={copyPath} />
        {onReveal ? (
          <ContextMenuItem onSelect={onReveal}>
            <FolderSearchIcon />
            {_t("action.revealInFiles")}
          </ContextMenuItem>
        ) : null}
        {copyPath ? (
          <ContextMenuItem
            onSelect={() => {
              void copyTextToClipboard(copyPath).then((ok) => (ok ? toast(_t("copy.copiedPath")) : toast.error(_t("copy.failed"))))
            }}
          >
            <CopyIcon />
            {_t("copy.path")}
          </ContextMenuItem>
        ) : null}
      </ContextMenuContent>
    </ContextMenu>
  )
}

function refHint(ref: FileRef): string {
  return ref.line ? `${ref.path}:${ref.line}${ref.column ? `:${ref.column}` : ""}` : ref.path
}

/**
 * 回复里的文件引用（L68 第 10–13 条）：彩色文件图标 + 文件名（完整路径在提示里）；点了新标签页打开（点的时候才找文件），右键定位 / 复制路径。
 */
export function FileRefToken({ text, fileRef, context }: { text?: string; fileRef: FileRef; context?: AgentDeliverableContext }) {
  const onOpen = context?.onOpenFileRef ? () => context.onOpenFileRef?.(fileRef) : undefined
  const onReveal = context?.onRevealFileRef ? () => context.onRevealFileRef?.(fileRef) : undefined
  return (
    <RevealMenu onReveal={onReveal} copyPath={fileRef.path}>
      <DeliverableToken
        label={text ?? fileRefDisplay(fileRef)}
        hint={refHint(fileRef)}
        icon={{ kind: fileRef.folder ? "folder" : "file", name: fileRefName(fileRef) }}
        onOpen={onOpen}
      />
    </RevealMenu>
  )
}

/** 反引号里整段是文件路径：行内代码里只显示文件名（带行号），前面一枚彩色文件图标；提示里是完整路径，点了打开，右键定位 / 复制路径。 */
export function CodeFileRef({ fileRef, context }: { fileRef: FileRef; context?: AgentDeliverableContext }) {
  const onOpen = context?.onOpenFileRef ? () => context.onOpenFileRef?.(fileRef) : undefined
  const onReveal = context?.onRevealFileRef ? () => context.onRevealFileRef?.(fileRef) : undefined
  const name = fileRefName(fileRef)
  return (
    <RevealMenu onReveal={onReveal} copyPath={fileRef.path} hint={refHint(fileRef)}>
      <code
          data-file-ref=""
          role={onOpen ? "button" : undefined}
          tabIndex={onOpen ? 0 : undefined}
          onClick={
            onOpen
              ? (event) => {
                  event.stopPropagation()
                  onOpen()
                }
              : undefined
          }
          onKeyDown={
            onOpen
              ? (event) => {
                  if (event.key === "Enter" || event.key === " ") {
                    event.preventDefault()
                    onOpen()
                  }
                }
              : undefined
          }
        >
        <IconGluedLabel
          label={fileRefDisplay(fileRef)}
          icon={
            fileRef.folder ? (
              <FolderTypeIcon name={name} className="vtl-code-file-icon" />
            ) : (
              <FileTypeIcon name={name} className="vtl-code-file-icon" />
            )
          }
        />
      </code>
    </RevealMenu>
  )
}

/** 产物标记 [[artifact:… artifact://<id>|名字]]（L68 第 12、13 条）：点了侧边打开产物标签页，右键定位交付时的源文件。 */
export function ArtifactToken({ artifactId, label, context }: { artifactId: string; label: string; context?: AgentDeliverableContext }) {
  const name = label.trim() || artifactId
  const onOpen = context?.onOpenArtifact ? () => context.onOpenArtifact?.({ id: artifactId, name }) : undefined
  const onReveal = context?.onRevealArtifact ? () => context.onRevealArtifact?.(artifactId) : undefined
  return (
    <RevealMenu onReveal={onReveal}>
      <DeliverableToken label={name} hint={name} icon={{ kind: "file", name }} onOpen={onOpen} />
    </RevealMenu>
  )
}

export function DeliverableChip({
  label,
  target,
  context,
  broken = false,
}: {
  label: string
  target: string
  context?: AgentDeliverableContext
  /** 本来要画成图片、加载失败了：坏图图标，提示里写明失败。 */
  broken?: boolean
}) {
  const _t = useT(NS)
  const kind = context?.classify?.(target) ?? "url"
  const display = label.trim() || deliverableFilename(target)
  return (
    <DeliverableActionsMenu
      context={context}
      request={{ target, kind, label: display }}
    >
      <DeliverableToken
        label={display}
        hint={broken ? _t("media.imageLoadFailed", { target }) : target}
        icon={broken ? { kind: "broken" } : iconForTarget(target, kind === "url" && isWebTarget(target))}
        onOpen={
          context?.onOpen
            ? () => context.onOpen?.({ target, kind, label: display })
            : !isWebTarget(target) && !target.toLowerCase().startsWith("data:") && context?.onOpenFileRef
              ? () => context.onOpenFileRef?.({ path: target })
              : undefined
        }
      />
    </DeliverableActionsMenu>
  )
}

export function ServiceChip({
  label,
  target,
  context,
}: {
  label: string
  target: string
  context?: AgentDeliverableContext
}) {
  let display = label.trim()
  if (!display) {
    try {
      const url = new URL(target)
      display = url.host + (url.pathname !== "/" ? url.pathname : "")
    } catch {
      display = target
    }
  }
  const request: AgentDeliverableOpenRequest = { target, kind: "service", label: display }
  return (
    <DeliverableActionsMenu context={context} request={request}>
      <DeliverableToken
        label={display}
        hint={target}
        icon={{ kind: "web" }}
        onOpen={() => {
          if (context?.onOpen) {
            context.onOpen(request)
            return
          }
          window.open(target, "_blank", "noopener,noreferrer")
        }}
      />
    </DeliverableActionsMenu>
  )
}
