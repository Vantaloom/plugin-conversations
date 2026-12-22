import { ClipboardListIcon } from "lucide-react"
import * as React from "react"
import type { ReactNode } from "react"

import type { AgentDeliverableContext } from "./types"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"

import { fileRefLinkLabel, parseFileRefTarget } from "./file-refs"
import {
  artifactIdOf,
  deliverableFilename,
  type InlineToken,
  linkRendering,
  parseInlineMarkdown,
} from "./inline-tokens"
import {
  getMarkdownBlocks,
  StreamingMarkdownParser,
  type AgentMarkdownBlock,
} from "./markdown-blocks"
import { MarkdownCodeBlock, MarkdownList, MarkdownTable } from "./markdown-widgets"
import {
  ArtifactToken,
  CodeFileRef,
  DeliverableChip,
  DeliverableImage,
  DeliverableVideo,
  FileRefToken,
  ServiceChip,
} from "./markdown/deliverable-media"
import { InlineMath, loadKatex, MathBlock } from "./markdown/math-katex"
import { MermaidDiagram } from "./markdown/mermaid-diagram"
import { SessionLinkToken } from "./markdown/session-link-token"
import { parseSessionLink } from "./session-links"

function pushFadingText(
  nodes: ReactNode[],
  text: string,
  startOffset: number,
  fadeStart: number,
  keyPrefix: string
) {
  if (!text) return

  const endOffset = startOffset + text.length
  if (fadeStart <= startOffset) {
    nodes.push(
      <span
        className="vtl-agent-stream-fade-text"
        key={`${keyPrefix}-fade-${startOffset}`}
      >
        {text}
      </span>
    )
    return
  }

  if (fadeStart >= endOffset) {
    nodes.push(text)
    return
  }

  const splitIndex = fadeStart - startOffset
  nodes.push(text.slice(0, splitIndex))
  nodes.push(
    <span
      className="vtl-agent-stream-fade-text"
      key={`${keyPrefix}-fade-${startOffset}`}
    >
      {text.slice(splitIndex)}
    </span>
  )
}

function renderInlineMarkdown(
  text: string,
  fadeStart = Number.POSITIVE_INFINITY,
  deliverable?: AgentDeliverableContext
): ReactNode[] {
  return renderInlineTokens(
    parseInlineMarkdown(text, Boolean(deliverable)),
    fadeStart,
    deliverable
  )
}

function renderInlineTokens(
  tokens: readonly InlineToken[],
  fadeStart: number,
  deliverable: AgentDeliverableContext | undefined
): ReactNode[] {
  const nodes: ReactNode[] = []
  for (const token of tokens) {
    const key = `${token.kind}-${token.start}`
    switch (token.kind) {
      case "text":
        pushFadingText(nodes, token.text, token.start, fadeStart, key)
        break
      case "file":
        nodes.push(<FileRefToken key={key} fileRef={token.ref} context={deliverable} />)
        break
      case "artifact": {
        const artifactId = artifactIdOf(token.target)
        if (artifactId) {
          nodes.push(<ArtifactToken key={key} artifactId={artifactId} label={token.label} context={deliverable} />)
          break
        }
        const src =
          token.type === "image" || token.type === "video"
            ? (deliverable?.resolveImageSrc?.(token.target) ?? token.target)
            : token.target
        if (token.type === "image") {
          nodes.push(
            <DeliverableImage
              key={key}
              src={src}
              alt={token.label || deliverableFilename(token.target)}
              target={token.target}
              context={deliverable}
            />
          )
        } else if (token.type === "video") {
          nodes.push(
            <DeliverableVideo
              key={key}
              src={src}
              label={token.label || deliverableFilename(token.target)}
              target={token.target}
              context={deliverable}
            />
          )
        } else if (token.type === "service") {
          nodes.push(
            <ServiceChip
              key={key}
              label={token.label}
              target={token.target}
              context={deliverable}
            />
          )
        } else {
          nodes.push(
            <DeliverableChip
              key={key}
              label={token.label}
              target={token.target}
              context={deliverable}
            />
          )
        }
        break
      }
      case "image": {
        const src = deliverable?.resolveImageSrc?.(token.target) ?? token.target
        nodes.push(
          <DeliverableImage
            key={key}
            src={src}
            alt={token.label}
            target={token.target}
            context={deliverable}
          />
        )
        break
      }
      case "autolink":
        nodes.push(
          <a key={key} href={token.url} target="_blank" rel="noreferrer noopener">
            {token.url}
          </a>
        )
        break
      case "link": {
        const rendering = linkRendering(token.target, Boolean(deliverable), Boolean(deliverable?.sessionLinks))
        if (rendering === "session") {
          nodes.push(
            <SessionLinkToken
              key={key}
              link={parseSessionLink(token.target)!}
              authored={token.label}
              links={deliverable!.sessionLinks!}
            />
          )
        } else if (rendering === "image") {
          const src = deliverable?.resolveImageSrc?.(token.target) ?? token.target
          nodes.push(
            <DeliverableImage
              key={key}
              src={src}
              alt={token.label || deliverableFilename(token.target)}
              target={token.target}
              context={deliverable}
            />
          )
        } else if (rendering === "file") {
          const fileRef = parseFileRefTarget(token.target, "link")!
          nodes.push(
            <FileRefToken
              key={key}
              text={fileRefLinkLabel(token.label, fileRef)}
              fileRef={fileRef}
              context={deliverable}
            />
          )
        } else {
          nodes.push(
            <a key={key} href={token.target} target="_blank" rel="noreferrer noopener">
              {token.label || token.target}
            </a>
          )
        }
        break
      }
      case "math":
        nodes.push(<InlineMath key={key} tex={token.tex} />)
        break
      case "strong-em":
        nodes.push(
          <strong key={key}>
            <em>{renderInlineTokens(token.children, fadeStart, deliverable)}</em>
          </strong>
        )
        break
      case "strong":
        nodes.push(
          <strong key={key}>
            {renderInlineTokens(token.children, fadeStart, deliverable)}
          </strong>
        )
        break
      case "em":
        nodes.push(
          <em key={key}>{renderInlineTokens(token.children, fadeStart, deliverable)}</em>
        )
        break
      case "del":
        nodes.push(
          <del key={key}>{renderInlineTokens(token.children, fadeStart, deliverable)}</del>
        )
        break
      case "code": {
        if (token.machinePath) {
          nodes.push(
            <Hint key={key} label={token.content} side="top">
              <code data-machine-path="">{token.machinePath}</code>
            </Hint>
          )
          break
        }
        if (token.fileRef) {
          nodes.push(<CodeFileRef key={key} fileRef={token.fileRef} context={deliverable} />)
          break
        }
        const inner: ReactNode[] = []
        pushFadingText(inner, token.content, token.start, fadeStart, "code")
        nodes.push(<code key={key}>{inner}</code>)
        break
      }
    }
  }
  return nodes
}

function AgentMarkdown({
  content,
  isStreaming = false,
  deliverable,
}: {
  content: string
  isStreaming?: boolean
  deliverable?: AgentDeliverableContext
}) {
  const streamParserRef = React.useRef<StreamingMarkdownParser | null>(null)
  let blocks: AgentMarkdownBlock[]
  if (isStreaming) {
    streamParserRef.current ??= new StreamingMarkdownParser()
    blocks = streamParserRef.current.parse(content)
  } else {
    streamParserRef.current = null
    blocks = getMarkdownBlocks(content)
  }
  const fadeStart = isStreaming
    ? Math.max(0, content.length - 14)
    : Number.POSITIVE_INFINITY

  return (
    <div className="vtl-agent-markdown">
      {blocks.map((block, blockIndex) => {
        const next = blocks[blockIndex + 1]
        const settled = next !== undefined && next.start <= fadeStart
        return (
          <MarkdownBlockView
            key={`block-${blockIndex}`}
            block={block}
            fadeStart={settled ? Number.POSITIVE_INFINITY : fadeStart}
            deliverable={deliverable}
          />
        )
      })}
    </div>
  )
}

const MarkdownBlockView = React.memo(function MarkdownBlockView({
  block,
  fadeStart,
  deliverable,
}: {
  block: AgentMarkdownBlock
  fadeStart: number
  deliverable?: AgentDeliverableContext
}) {
  const localFadeStart = fadeStart - block.start
  const renderInline = (text: string, start: number) =>
    renderInlineMarkdown(text, fadeStart - start, deliverable)

  if (block.kind === "code") {
    if (block.lang === "mermaid" && block.closed) {
      return (
        <div className="vtl-mermaid">
          <MermaidDiagram code={block.text} />
        </div>
      )
    }
    return <MarkdownCodeBlock code={block.text} lang={block.lang} />
  }

  if (block.kind === "hr") {
    return <hr />
  }

  if (block.kind === "heading") {
    const Heading = `h${Math.min(6, Math.max(1, block.depth))}` as
      | "h1"
      | "h2"
      | "h3"
      | "h4"
      | "h5"
      | "h6"
    return (
      <Heading>
        {/* L57：Codex 计划模式的计划标题（紧跟 <proposed_plan>）。宽度算进 row-layout 的标题首行（PLAN_MARK_EM）。 */}
        {block.plan ? <ClipboardListIcon aria-hidden className="vtl-agent-plan-mark text-info-ink" /> : null}
        {renderInlineMarkdown(block.text, localFadeStart, deliverable)}
      </Heading>
    )
  }

  if (block.kind === "list") {
    return <MarkdownList block={block} renderInline={renderInline} />
  }

  if (block.kind === "math") {
    return <MathBlock tex={block.text} />
  }

  if (block.kind === "table") {
    return <MarkdownTable block={block} renderInline={renderInline} />
  }

  if (block.kind === "blockquote") {
    return (
      <blockquote className="vtl-agent-markdown-quote">
        {block.blocks.map((inner, innerIndex) => (
          <MarkdownBlockView
            key={`quote-${innerIndex}`}
            block={inner}
            fadeStart={fadeStart}
            deliverable={deliverable}
          />
        ))}
      </blockquote>
    )
  }

  return (
    <p>
      {block.lines.map((line, lineIndex) => (
        <React.Fragment key={`line-${lineIndex}`}>
          {lineIndex > 0 && <br />}
          {renderInlineMarkdown(
            line.text.trim(),
            fadeStart - line.start,
            deliverable
          )}
        </React.Fragment>
      ))}
    </p>
  )
})

export { AgentMarkdown, DeliverableImage, loadKatex, MermaidDiagram }
