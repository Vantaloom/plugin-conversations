// 属性菜单：外壳只有标题「属性」，每一行都是插槽 CONVERSATION_SLOTS.headerProperties 里的一项。
// 内置的五行（创建者、启用的插件、订阅者、文件夹、标签）也是这个插件自己放进去的，别的插件照样能加 / 换。

import * as React from "react"
import { FolderIcon, ListIcon, PlusIcon, TagIcon, Trash2Icon, UserRoundIcon } from "lucide-react"

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { Slot } from "@vantaloom/workbench-kernel"

import { useConversationFolders, useConversations, useConversationTags } from "../modules/conversation-data/api"
import { CONVERSATION_SLOTS, type ConversationHeaderContext } from "../modules/conversation/extension-points"
import { Menu, MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { PaneIconButton } from "@vantaloom/plugin-sdk/shared/pane-icon-button"

import { InfoTip } from "./info-tip"
import { t, useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export function PropertiesMenu({ context }: { context: ConversationHeaderContext }) {
  const _t = useT(NS)
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <PaneIconButton label={_t("props.button")}>
          <ListIcon />
        </PaneIconButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className={MENU_CONTENT_CLASS}>
        <DropdownMenuLabel>{_t("props.title")}</DropdownMenuLabel>
        <Slot<ConversationHeaderContext> id={CONVERSATION_SLOTS.headerProperties} context={context} />
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/* ---------------------------------------------------------------- 内置的五行 */

// 右边的数值靠右、箭头紧跟（子菜单触发器自带的箭头本来也是 ml-auto，会和数值平分空白）。
const subTrigger = "[&>svg:last-child]:ml-0"
const value = "ml-auto truncate text-muted-foreground"

function fmtDate(ms?: number): string {
  if (!ms) return t(NS, "stat.unknown")
  const d = new Date(ms)
  const pad = (n: number) => String(n).padStart(2, "0")
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

const LEGACY_SELF_TOKENS = new Set(["self", /* i18n-allow: legacy persisted self token */ "你", "You"])

function isSelfToken(token: string): boolean {
  return LEGACY_SELF_TOKENS.has(token)
}

export function CreatorProperty({ snapshot }: ConversationHeaderContext) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  const record = snapshot.record
  const creator =
    !record.createdBy || isSelfToken(record.createdBy)
      ? _t("props.you")
      : tl(record.createdBy, NS)
  return (
    <DropdownMenuItem onSelect={(event) => event.preventDefault()}>
      <UserRoundIcon />
      {_t("props.createdBy")}<span className="ml-auto flex min-w-0 items-center gap-1.5">
        {/* 名字前一个小圆写首字；名字本身就一个字（「你」）或就是当前用户（You）时圆就不画了。 */}
        {creator.length > 1 && creator !== _t("props.you") ? (
          <span className="grid size-4.5 shrink-0 place-items-center rounded-full bg-muted text-caption text-muted-foreground">
            {creator.slice(0, 1)}
          </span>
        ) : null}
        <span className="truncate">{creator}</span>
      </span>
      <InfoTip text={_t("props.createdAt", { date: fmtDate(record.createdAt) })} />
    </DropdownMenuItem>
  )
}

export function FolderProperty({ snapshot }: ConversationHeaderContext) {
  const _t = useT(NS)
  const conversations = useConversations()
  const folders = useConversationFolders()
  const record = snapshot.record
  const folder = folders.find((f) => f.id === record.folderId)
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger className={subTrigger}>
        <FolderIcon />
        {_t("props.folder")}<span className={value}>{folder?.name ?? ""}</span>
      </DropdownMenuSubTrigger>
      <DropdownMenuSubContent className={MENU_CONTENT_CLASS}>
        {[{ id: "", name: _t("props.noFolder") }, ...folders].map((f) => (
          <Menu.ChoiceItem
            key={f.id || "none"}
            label={f.name}
            selected={(record.folderId ?? "") === f.id}
            onSelect={() => conversations.update(record.id, { folderId: f.id || undefined })}
          />
        ))}
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  )
}

export function TagsProperty({ snapshot }: ConversationHeaderContext) {
  const _t = useT(NS)
  const conversations = useConversations()
  const catalogTags = useConversationTags()
  const record = snapshot.record
  const tags = record.tags ?? []
  const [draftTag, setDraftTag] = React.useState("")

  const submitNewTag = () => {
    const clean = draftTag.trim()
    if (!clean) return
    conversations.upsertTag(clean)
    if (!tags.includes(clean)) {
      conversations.update(record.id, { tags: [...tags, clean] })
    }
    setDraftTag("")
  }

  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger className={subTrigger}>
        <TagIcon />
        {_t("props.tags")}<span className={value}>{tags.length > 0 ? tags.join(", ") : ""}</span>
      </DropdownMenuSubTrigger>
      <DropdownMenuSubContent className={MENU_CONTENT_CLASS}>
        <div
          className="flex items-center gap-1 px-1.5 py-1"
          onKeyDown={(event) => event.stopPropagation()}
        >
          <input
            type="text"
            value={draftTag}
            onChange={(event) => setDraftTag(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter" && !event.nativeEvent.isComposing) {
                event.preventDefault()
                submitNewTag()
              }
            }}
            placeholder={_t("props.newTagPlaceholder")}
            aria-label={_t("props.newTagPlaceholder")}
            className="h-6 min-w-0 flex-1 rounded-md border border-border bg-background px-2 text-caption text-foreground outline-none select-text placeholder:text-muted-foreground focus:border-foreground/30"
          />
          {draftTag.trim() ? (
            <Hint label={_t("props.newTagPlaceholder")} side="top">
              <button
                type="button"
                aria-label={_t("props.newTagPlaceholder")}
                onClick={submitNewTag}
                className="grid size-6 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <PlusIcon className="size-3.5" />
              </button>
            </Hint>
          ) : null}
        </div>
        {catalogTags.length > 0 ? <DropdownMenuSeparator /> : null}
        {catalogTags.map((tag) => (
          <div key={tag} className="group/tag flex items-center gap-0.5">
            <div className="min-w-0 flex-1">
              <Menu.CheckItem
                label={tag}
                checked={tags.includes(tag)}
                onCheckedChange={(checked) =>
                  conversations.update(record.id, {
                    tags: checked ? [...tags, tag] : tags.filter((item) => item !== tag),
                  })
                }
              />
            </div>
            <Hint label={_t("props.deleteTag", { tag })} side="right">
              <button
                type="button"
                aria-label={_t("props.deleteTag", { tag })}
                onClick={(event) => {
                  event.preventDefault()
                  event.stopPropagation()
                  conversations.deleteTag(tag)
                }}
                className="mr-1 grid size-5 shrink-0 place-items-center rounded-md text-muted-foreground opacity-0 transition-opacity group-hover/tag:opacity-100 hover:bg-destructive/15 hover:text-destructive focus-visible:opacity-100"
              >
                <Trash2Icon className="size-3" />
              </button>
            </Hint>
          </div>
        ))}
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  )
}

export const BUILTIN_PROPERTIES: Array<{ id: string; order: number; Row: React.ComponentType<ConversationHeaderContext> }> = [
  { id: "creator", order: 10, Row: CreatorProperty },
  { id: "folder", order: 40, Row: FolderProperty },
  { id: "tags", order: 50, Row: TagsProperty },
]
