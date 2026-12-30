// 缝 CONVERSATION_SEAMS.title 的默认实现：单击标题，下面弹一个带铅笔的输入框改名
// （回车保存、Esc 放弃、点别处也保存）。「…」里的重命名、Ctrl+Alt+R 经 open 也会打开它。

import * as React from "react"
import { CopyIcon, PencilIcon } from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuShortcut,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { Popover, PopoverContent, PopoverTrigger } from "@vantaloom/ui/components/popover"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"

import { useConversations } from "../modules/conversation-data/api"
import type { ConversationTitleProps } from "../modules/conversation/extension-points"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export function TitleEditor({ conversationId, title, open, onOpenChange }: ConversationTitleProps) {
  const _t = useT(NS)
  const conversations = useConversations()
  const [draft, setDraft] = React.useState(title)
  const inputRef = React.useRef<HTMLInputElement>(null)
  const cancelRef = React.useRef(false)

  React.useEffect(() => {
    if (open) {
      setDraft(title)
      cancelRef.current = false
    }
  }, [open, title])

  const commit = () => {
    const next = draft.trim()
    if (!cancelRef.current && next && next !== title) conversations.update(conversationId, { title: next })
    onOpenChange(false)
  }

  return (
    <ContextMenu>
      <Popover open={open} onOpenChange={(next) => (next ? onOpenChange(true) : commit())}>
        <Hint label={_t("action.rename")} shortcut="Ctrl+Alt+R" side="bottom" disabled={open}>
          <ContextMenuTrigger asChild>
            <PopoverTrigger asChild>
              <button
                type="button"
                className="vtl-conv-title"
                data-open={open ? "" : undefined}
              >
                {title}
              </button>
            </PopoverTrigger>
          </ContextMenuTrigger>
        </Hint>
        <PopoverContent
          align="start"
          sideOffset={6}
          className="w-80 p-1"
          onOpenAutoFocus={(event) => {
            event.preventDefault()
            inputRef.current?.focus()
            inputRef.current?.select()
          }}
          onEscapeKeyDown={() => {
            cancelRef.current = true
          }}
        >
          <label className="flex h-8 items-center gap-2 rounded-md px-2">
            <PencilIcon className="size-4 shrink-0 text-muted-foreground" />
            <input
              ref={inputRef}
              value={draft}
              aria-label={_t("title.inputAria")}
              onChange={(event) => setDraft(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter" && !event.nativeEvent.isComposing) {
                  event.preventDefault()
                  commit()
                }
              }}
              className="min-w-0 flex-1 bg-transparent text-body text-foreground outline-none"
            />
          </label>
        </PopoverContent>
      </Popover>
      <ContextMenuContent menuTarget={{ kind: "conversations.title", id: conversationId }} className="min-w-44">
        <ContextMenuItem onSelect={() => onOpenChange(true)}>
          <PencilIcon />
          {_t("action.rename")}<ContextMenuShortcut>Ctrl+Alt+R</ContextMenuShortcut>
        </ContextMenuItem>
        <ContextMenuItem
          onSelect={() => {
            void copyTextToClipboard(title).then((ok) => {
              if (ok) toast.success(_t("toast.copiedTitle"))
              else toast.error(_t("toast.copyFailed"))
            })
          }}
        >
          <CopyIcon />
          {_t("title.copy")}</ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  )
}
