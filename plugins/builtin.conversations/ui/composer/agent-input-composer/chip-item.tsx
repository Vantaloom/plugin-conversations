import { XIcon } from "lucide-react"

import { Badge } from "@vantaloom/ui/components/badge"
import { cn } from "@vantaloom/ui/lib/utils"
import type { AgentInputChip } from "./types"

function AgentInputChipItem({
  chip,
  removeLabel,
}: {
  chip: AgentInputChip
  removeLabel: string
}) {
  return (
    <Badge
      variant="secondary"
      data-tone={chip.tone}
      className={cn(
        // Claude Desktop 风：白底细边框小胶囊，浮在输入框上方。
        "h-6 max-w-full gap-1 rounded-lg border border-border bg-background px-2 font-normal text-foreground/80 shadow-xs",
        chip.tone === "success" &&
          "border-primary/25 bg-primary/10 text-foreground",
        chip.tone === "warning" &&
          "border-destructive/25 bg-destructive/10 text-foreground"
      )}
    >
      {chip.icon && (
        <span className="grid size-3.5 shrink-0 place-items-center [&_svg]:size-3">
          {chip.icon}
        </span>
      )}
      <span className="truncate">{chip.label}</span>
      {chip.onRemove && (
        <button
          type="button"
          className="-mr-0.5 grid size-4 shrink-0 place-items-center rounded-sm text-muted-foreground transition-colors hover:bg-background hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:outline-none"
          aria-label={`${removeLabel} ${chip.id}`}
          onClick={() => chip.onRemove?.(chip.id)}
        >
          <XIcon className="size-3" />
        </button>
      )}
    </Badge>
  )
}

export { AgentInputChipItem }
