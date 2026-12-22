// 自定义智能体一行末尾的「…」菜单：导入这个智能体本机已有的会话（L45，适配器支持时才有）；删除要按住（L49，沿用回退用的
// HoldConfirmItem，不是一点就删）。

import * as React from "react"
import { ImportIcon, MoreHorizontalIcon, Trash2Icon } from "lucide-react"

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"

import { HoldConfirmItem } from "@vantaloom/plugin-sdk/shared/hold-confirm-item"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../i18n"
import { NS as IMPORT_NS } from "../import-sessions/i18n"

export function AgentRowMenu({
  deleting,
  onDelete,
  onImportSessions,
}: {
  deleting: boolean
  onDelete: () => void
  /** 打开「导入已有会话」；不给 = 这家适配器不支持导入，菜单里没有这一项。 */
  onImportSessions?: () => void
}) {
  const _t = useT(NS)
  const _ti = useT(IMPORT_NS)
  const [open, setOpen] = React.useState(false)
  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <Hint label={_t("overview.moreActions")} side="top">
        <DropdownMenuTrigger asChild>
          <button
            type="button"
            aria-label={_t("overview.moreActions")}
            disabled={deleting}
            className="grid size-7 shrink-0 place-items-center rounded-md text-muted-foreground outline-none transition-colors hover:bg-foreground/[0.07] hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 data-[state=open]:bg-foreground/[0.07]"
          >
            <MoreHorizontalIcon className="size-4" />
          </button>
        </DropdownMenuTrigger>
      </Hint>
      <DropdownMenuContent align="end" className={MENU_CONTENT_CLASS}>
        {onImportSessions ? (
          <DropdownMenuItem disabled={deleting} onSelect={onImportSessions}>
            <ImportIcon />
            <span className="min-w-0 flex-1 truncate">{_ti("menu.import")}</span>
          </DropdownMenuItem>
        ) : null}
        <HoldConfirmItem
          item={DropdownMenuItem}
          icon={Trash2Icon}
          label={_t("overview.deleteDerived")}
          status={_t("overview.deleteHold")}
          disabled={deleting}
          onConfirm={() => {
            setOpen(false)
            onDelete()
          }}
        />
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
