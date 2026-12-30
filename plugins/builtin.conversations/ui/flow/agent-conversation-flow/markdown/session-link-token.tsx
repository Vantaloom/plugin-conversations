// 回复里的会话链接（L55）：和文件引用同一种 token（L68）——智能体图标和标题第一个字粘在一起，标题是会话**当前**的
// （宿主给，跟着改名变；带轮次的后面跟「第 N 轮」），悬停是完整链接；点了打开那个会话（找不到宿主提示），右键复制链接。
// 字由 session-links.ts 的 sessionLinkText 定，行高（row-layout）用同一个，宽度对得上。

import * as React from "react"
import { LinkIcon } from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import {
  PROMPT_TOKEN_CLASS,
  PROMPT_TOKEN_ICON_CLASS,
  PROMPT_TOKEN_NAME_CLASS,
} from "../../../modules/composer/prompt-tokens"

import { NS } from "../../i18n"
import { type SessionLink, sessionLinkText } from "../session-links"
import type { AgentSessionLinks } from "../types"
import { IconGluedLabel } from "./deliverable-media"

export function SessionLinkToken({
  link,
  authored,
  links,
}: {
  link: SessionLink
  /** 作者写的链接文字（会话不在会话记录里时才显示它）。 */
  authored: string
  links: AgentSessionLinks
}) {
  const _t = useT(NS)
  const read = React.useCallback(() => links.label(link), [links, link])
  const resolved = React.useSyncExternalStore(links.subscribe, read, read)
  const label = sessionLinkText(resolved, authored, link)
  const open = () => links.open(link)
  const copy = () => {
    void copyTextToClipboard(link.href).then((ok) => (ok ? toast(_t("copy.copiedLink")) : toast.error(_t("copy.failed"))))
  }
  return (
    <ContextMenu>
      <Hint label={link.href} side="top">
        <ContextMenuTrigger asChild>
          <span
            role="link"
            tabIndex={0}
            className={PROMPT_TOKEN_CLASS}
            data-tone="deliverable"
            data-interactive=""
            data-session-link=""
            onClick={(event) => {
              event.stopPropagation()
              open()
            }}
            onKeyDown={(event) => {
              if (event.key === "Enter" || event.key === " ") {
                event.preventDefault()
                open()
              }
            }}
          >
            <IconGluedLabel
              label={label}
              className={PROMPT_TOKEN_NAME_CLASS}
              icon={
                <span className={PROMPT_TOKEN_ICON_CLASS} aria-hidden>
                  {links.renderIcon(link)}
                </span>
              }
            />
          </span>
        </ContextMenuTrigger>
      </Hint>
      <ContextMenuContent menuTarget={{ kind: "conversations.link" }}>
        <ContextMenuItem onSelect={copy}>
          <LinkIcon />
          {_t("copy.link")}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  )
}
