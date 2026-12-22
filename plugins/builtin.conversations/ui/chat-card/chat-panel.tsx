// 右侧卡片里的「对话」面板：在卡片里接着当前会话聊（旁问）。卡片默认宽 390px，排版按窄列来。

import { Seam } from "@vantaloom/workbench-kernel"

import { CompanionPanel } from "@vantaloom/plugin-sdk/plugins/companion/api"
import { useCurrentConversationId } from "../modules/conversation/api"
import { CONVERSATION_SEAMS, type ConversationPaneProps } from "../modules/conversation/extension-points"
import { useConversation } from "../modules/conversation-data/api"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"

function ActiveSideChatBody({ conversationId }: { conversationId: string }) {
  const snapshot = useConversation(`side:${conversationId}`)
  return (
    <Seam<ConversationPaneProps>
      id={CONVERSATION_SEAMS.panel}
      props={{ conversation: snapshot.record, groupId: conversationId, compact: true }}
    />
  )
}

export function ChatCompanionPanel() {
  const _t = useT(NS)
  const conversationId = useCurrentConversationId()
  return (
    <CompanionPanel scroll={false} header={{ panelId: "chat", title: _t("panel.title") }}>
      {conversationId ? (
        <ActiveSideChatBody conversationId={conversationId} />
      ) : (
        <EmptyState compact description={_t("panel.noConversation")} className="h-full" />
      )}
    </CompanionPanel>
  )
}
