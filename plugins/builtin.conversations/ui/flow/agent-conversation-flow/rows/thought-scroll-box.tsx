import * as React from "react"

/**
 * 思考正文的固定高度滚动框（#261）：最多 6 行高，超出在框里滚（滚动条隐藏）。
 * 流式时贴底跟随最新内容；用户在框里往上翻了就不再拽回去，翻回底部再恢复跟随。
 */
function ThoughtScrollBox({
  isStreaming,
  contentKey,
  className = "vtl-agent-thought-detail vtl-agent-thought-scroll",
  children,
}: {
  isStreaming: boolean
  contentKey: string
  /** 来信正文也用这个框（rows/mail-line.tsx），只换样式类。 */
  className?: string
  children: React.ReactNode
}) {
  const ref = React.useRef<HTMLDivElement>(null)
  const followRef = React.useRef(true)
  const [clippedTop, setClippedTop] = React.useState(false)
  // 下面还有没露出来的内容（「工作了」组里思考框只有两行高，靠底部渐隐提示还有）。
  const [clippedBottom, setClippedBottom] = React.useState(false)
  const measure = React.useCallback((el: HTMLDivElement) => {
    setClippedTop(el.scrollTop > 2)
    setClippedBottom(el.scrollHeight - el.scrollTop - el.clientHeight > 2)
  }, [])

  React.useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    if (isStreaming && followRef.current) {
      el.scrollTop = el.scrollHeight
    }
    measure(el)
  }, [contentKey, isStreaming, measure])

  return (
    <div
      ref={ref}
      className={className}
      data-clipped-top={clippedTop ? "true" : "false"}
      data-clipped-bottom={clippedBottom ? "true" : "false"}
      onScroll={(e) => {
        const el = e.currentTarget
        followRef.current =
          el.scrollHeight - el.scrollTop - el.clientHeight < 8
        measure(el)
      }}
    >
      {children}
    </div>
  )
}

export { ThoughtScrollBox }
