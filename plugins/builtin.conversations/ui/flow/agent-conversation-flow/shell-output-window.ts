export type ShellOutputPage = {
  output: string
  startOffset?: number
  endOffset?: number
  totalBytes?: number
  hasEarlier?: boolean
  hasMore?: boolean
  truncated?: boolean
  source?: string
  reset?: boolean
  outputError?: string
  /** Why the command itself failed (task error), as opposed to outputError. */
  diagnostic?: string
}

export type ShellOutputReadOptions = {
  before?: number
  after?: number
  limit?: number
  signal?: AbortSignal
}

export type ShellOutputReader = (
  commandId: string,
  options: ShellOutputReadOptions
) => Promise<ShellOutputPage>

export type ShellOutputBuffer = {
  pages: ShellOutputPage[]
  output: string
  start: number
  end: number
  total: number
  hasEarlier: boolean
  hasMore: boolean
  pageable: boolean
  diagnostic?: string
}

const MAX_WINDOW_BYTES = 256 * 1024

/** Merge only contiguous byte ranges; trim complete pages so UTF-8 cursors stay valid. */
export function mergeShellOutputPage(
  previous: ShellOutputBuffer | null,
  page: ShellOutputPage,
  direction: "latest" | "append" | "prepend"
): ShellOutputBuffer {
  const pageable =
    page.source === "log" &&
    typeof page.startOffset === "number" &&
    typeof page.endOffset === "number"
  let pages = [page]
  if (previous?.pageable && pageable && !page.reset && direction !== "latest") {
    if (direction === "append" && page.startOffset === previous.end) {
      pages =
        page.endOffset === page.startOffset
          ? previous.pages
          : [...previous.pages, page]
    } else if (direction === "prepend" && page.endOffset === previous.start) {
      pages =
        page.endOffset === page.startOffset
          ? previous.pages
          : [page, ...previous.pages]
    } else if (
      page.startOffset === page.endOffset ||
      (page.startOffset! >= previous.start && page.endOffset! <= previous.end)
    ) {
      pages = previous.pages
    }
  }
  const size = () =>
    pages.reduce(
      (sum, current) =>
        sum + ((current.endOffset ?? 0) - (current.startOffset ?? 0)),
      0
    )
  while (pages.length > 1 && size() > MAX_WINDOW_BYTES) {
    pages = direction === "prepend" ? pages.slice(0, -1) : pages.slice(1)
  }
  const first = pages[0]!
  const last = pages[pages.length - 1]!
  const start = first.startOffset ?? 0
  const end = last.endOffset ?? last.output.length
  const total = Math.max(
    page.totalBytes ?? 0,
    page.reset || direction === "latest" ? 0 : (previous?.total ?? 0),
    end
  )
  return {
    pages,
    output: pages.map((current) => current.output).join(""),
    start,
    end,
    total,
    pageable,
    hasEarlier: pageable ? start > 0 : Boolean(page.truncated),
    hasMore: pageable ? end < total : false,
    diagnostic: page.diagnostic ?? previous?.diagnostic,
  }
}
