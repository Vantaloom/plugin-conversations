import { InfoIcon } from "lucide-react"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"

/** 菜单条目右边的 ⓘ：悬停看说明。 */
export function InfoTip({ text }: { text: string }) {
  return (
    <Hint label={text} side="right" sideOffset={8}>
      <span className="ml-1 grid size-4 shrink-0 place-items-center text-muted-foreground/70">
        <InfoIcon className="size-3.5!" />
      </span>
    </Hint>
  )
}
