// 一轮交付的产物（L68 第 3–7 条）：挂在这一轮最后一行下面的一行圆角卡片。怎么排在 artifact-cards-layout.ts（行高按它
// 事先算好）；这里只按排好的画：小方卡是彩色文件图标 + 类型，图片 / SVG / HTML 是固定高、宽按比例的大卡（画出内容）；
// 放不下的最后一格是「还有 N 个」。点卡片侧边打开产物标签页，右键在文件浏览器里定位交付时的源文件。

import * as React from "react"

import { FileTypeIcon } from "@vantaloom/plugin-sdk/shared/file-icons"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { FadingImage } from "@vantaloom/plugin-sdk/shared/media/fading-image"

import { NS } from "../../i18n"
import {
  ARTIFACT_CARD,
  type ArtifactCardBox,
  layoutArtifactCards,
  middleEllipsis,
} from "../artifact-cards-layout"
import { RevealMenu } from "../markdown/deliverable-media"
import { PRETEXT_MEASURER } from "../row-layout/text-measure"
import type {
  AgentConversationFlowEvent,
  AgentDeliverableContext,
  FlowArtifact,
  FlowArtifactContent,
} from "../types"

const NAME_FONT = { size: 12, weight: 500 } as const
/** HTML 大卡里的页面按这个宽排版，再整页缩到卡片宽。 */
const HTML_LAYOUT_WIDTH = 640
const NO_CONTENT: FlowArtifactContent = Object.freeze({ loading: false })
const noopUnsubscribe = () => {}

function extensionLabel(name: string): string {
  const dot = name.lastIndexOf(".")
  return dot > 0 && name.length - dot <= 9 ? name.slice(dot + 1).toUpperCase() : ""
}

function measureName(text: string): number {
  return PRETEXT_MEASURER.naturalWidth([{ text, font: NAME_FONT }])
}

/** 这一行自己的宽（行高按同一个宽算的）：挂上去那一帧量（layout effect，画出来之前），之后跟着变。 */
function useOwnWidth(ref: React.RefObject<HTMLElement | null>): number {
  const [width, setWidth] = React.useState(0)
  React.useLayoutEffect(() => {
    const element = ref.current
    if (!element) return undefined
    const update = () => setWidth(element.getBoundingClientRect().width)
    update()
    const observer = new ResizeObserver(update)
    observer.observe(element)
    return () => observer.disconnect()
  }, [ref])
  return width
}

function useArtifactContent(context: AgentDeliverableContext | undefined, id: string, enabled: boolean): FlowArtifactContent {
  const subscribe = React.useCallback(
    (listener: () => void) => context?.subscribeArtifactContent?.(listener) ?? noopUnsubscribe,
    [context]
  )
  const get = React.useCallback(
    () => (enabled && context?.artifactContent ? context.artifactContent(id) : NO_CONTENT),
    [context, id, enabled]
  )
  return React.useSyncExternalStore(subscribe, get, get)
}

function VisualPreview({ artifact, box, context }: { artifact: FlowArtifact; box: ArtifactCardBox; context?: AgentDeliverableContext }) {
  const content = useArtifactContent(context, artifact.id, true)
  const isSvg = artifact.mimeType === "image/svg+xml" || artifact.name.toLowerCase().endsWith(".svg")
  const isHtml = artifact.kind === "html" || /\.html?$/i.test(artifact.name)
  const svgSrc = React.useMemo(
    () => (isSvg && content.text ? `data:image/svg+xml;charset=utf-8,${encodeURIComponent(content.text)}` : undefined),
    [isSvg, content.text]
  )
  if (isHtml && content.text) {
    const inner = box.width - 2
    const scale = inner / HTML_LAYOUT_WIDTH
    return (
      <iframe
        sandbox="allow-scripts"
        srcDoc={content.text}
        tabIndex={-1}
        aria-hidden
        loading="lazy"
        style={{ width: HTML_LAYOUT_WIDTH, height: ARTIFACT_CARD.previewHeight / scale, transform: `scale(${scale})` }}
      />
    )
  }
  const src = svgSrc ?? content.url
  // 缩略图加载完淡入（L70）；读不出来就是图标（点开的产物标签页里照实显示原因）。
  if (src) return <FadingImage src={src} alt={artifact.name} loading="lazy" fallback={<Glyph name={artifact.name} />} />
  return <Glyph name={artifact.name} />
}

function Glyph({ name }: { name: string }) {
  const type = extensionLabel(name)
  return (
    <span className="vtl-artifact-card-glyph">
      <FileTypeIcon name={name} />
      {type ? <span className="vtl-artifact-card-type">{type}</span> : null}
    </span>
  )
}

function ArtifactCard({
  artifact,
  box,
  context,
}: {
  artifact: FlowArtifact
  box: ArtifactCardBox
  context?: AgentDeliverableContext
}) {
  const nameWidth = box.width - 2 - 2 * ARTIFACT_CARD.namePadX - (box.big ? 16 : 0)
  const shownName = React.useMemo(() => middleEllipsis(artifact.name, nameWidth, measureName), [artifact.name, nameWidth])
  const card = (
    <button
      type="button"
      className="vtl-artifact-card"
      style={{ width: box.width, height: box.height }}
      aria-label={artifact.name}
      onClick={() => context?.onOpenArtifact?.({ id: artifact.id, name: artifact.name })}
    >
      <span className="vtl-artifact-card-preview">
        {box.big ? <VisualPreview artifact={artifact} box={box} context={context} /> : <Glyph name={artifact.name} />}
      </span>
      <span className="vtl-artifact-card-name">
        {box.big ? <FileTypeIcon name={artifact.name} /> : null}
        <span>{shownName}</span>
      </span>
    </button>
  )
  return (
    <RevealMenu
      onReveal={context?.onRevealArtifact ? () => context.onRevealArtifact?.(artifact.id) : undefined}
      hint={shownName === artifact.name ? undefined : artifact.name}
    >
      {card}
    </RevealMenu>
  )
}

export function ArtifactCardsRow({ event, deliverable }: { event: AgentConversationFlowEvent; deliverable?: AgentDeliverableContext }) {
  const _t = useT(NS)
  const rowRef = React.useRef<HTMLDivElement>(null)
  const width = useOwnWidth(rowRef)
  const artifacts = event.artifacts ?? []
  const layout = React.useMemo(() => layoutArtifactCards(artifacts, width), [artifacts, width])
  const byId = React.useMemo(() => new Map(artifacts.map((a) => [a.id, a])), [artifacts])
  return (
    <div ref={rowRef} className="vtl-agent-event-row" data-kind="artifacts" role="group" aria-label={_t("artifacts.row")}>
      {layout.lines.length > 0 ? (
        <div className="vtl-artifact-cards">
          {layout.lines.map((line, index) => (
            <div key={index} className="vtl-artifact-cards-line" style={{ height: line.height }}>
              {line.cards.map((box) => (
                <ArtifactCard key={box.id} artifact={byId.get(box.id)!} box={box} context={deliverable} />
              ))}
              {line.more ? <div className="vtl-artifact-card-more">{_t("artifacts.more", { count: line.more })}</div> : null}
            </div>
          ))}
        </div>
      ) : null}
    </div>
  )
}
