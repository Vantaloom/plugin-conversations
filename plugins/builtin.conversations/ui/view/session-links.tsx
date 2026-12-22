// 回复里的会话链接（L55 / L96 SH-7）交给对话流的那份办法（AgentDeliverableContext.sessionLinks）：字与图标取前端的会话记录
// （跨机链接未在目录里时按需懒拉取远端摘要并补标 `[机器名]`），轮次号问会话数据服务，打开走侧栏「点一个会话」与时间轴「跳到某一轮」。

import * as React from "react"
import { MessageSquareOffIcon } from "lucide-react"

import { toast } from "@vantaloom/ui/components/sonner"
import type { Context } from "@vantaloom/workbench-kernel"
import type { ConversationRecord, ConversationService } from "../modules/conversation-data/api"
import type { AgentSessionLinks, SessionLink } from "../modules/conversation-flow/api"
import { requestRoundJump } from "../../../builtin.conversation-timeline/ui/modules/conversation-timeline/api"
import { ConversationAgentGlyph, openConversation } from "../modules/conversation-list/api"
import type { TFunction } from "@vantaloom/plugin-sdk/shared/i18n"

import { openSessionLink, sessionLinkLabel } from "./session-link-model"

const REMOTE_SUMMARY_COOLDOWN_MS = 5_000

export function createSessionLinks(ctx: Context, conversations: ConversationService, _t: TFunction): AgentSessionLinks {
  // 会话目录按 id 查（目录每变一次重建一次，同一份目录只建一回）。
  let indexed: ReadonlyArray<ConversationRecord> | null = null
  let byId = new Map<string, ConversationRecord>()
  const attemptedRemoteAt = new Map<string, number>()

  const normalizeNode = (raw?: string): string => {
    const clean = raw?.trim() || ""
    if (!clean) return "local"
    return ctx.backend?.normalizeNodeId ? ctx.backend.normalizeNodeId(clean) : clean
  }

  const resolveMachineLabel = (rec: ConversationRecord | undefined, link: SessionLink): string | undefined => {
    const rawMachine = rec?.machine || link.machineId
    const clean = normalizeNode(rawMachine)
    if (!clean || clean === "local") return undefined
    const machine = ctx.machines.find(clean)
    if (machine?.isSelf) return undefined
    return machine?.name || clean
  }

  const record = (id: string): ConversationRecord | undefined => {
    const list = conversations.list()
    if (list !== indexed) {
      indexed = list
      byId = new Map(list.map((r) => [r.id, r]))
    }
    return byId.get(id)
  }

  const triggerPassiveRemoteFetch = (link: SessionLink) => {
    if (!link.machineId || !conversations.ensureRemoteConversationSummary) return
    const cleanMachine = normalizeNode(link.machineId)
    const key = `${cleanMachine}::${link.conversationId}`
    const lastAttempt = attemptedRemoteAt.get(key) ?? 0
    if (Date.now() - lastAttempt < REMOTE_SUMMARY_COOLDOWN_MS) return
    attemptedRemoteAt.set(key, Date.now())
    void conversations.ensureRemoteConversationSummary(cleanMachine, link.conversationId).catch(() => {})
  }

  return {
    label: (link) => {
      const rec = record(link.conversationId)
      if (!rec) triggerPassiveRemoteFetch(link)
      return sessionLinkLabel(
        rec,
        link.roundId ? conversations.roundNumber?.(link.conversationId, link.roundId) : undefined,
        (n) => _t("sessionLink.round", { n }),
        resolveMachineLabel(rec, link)
      )
    },
    subscribe: (listener) => {
      const unsubConv = conversations.subscribe(listener)
      const unsubMachines = ctx.machines.subscribe(listener)
      return () => {
        unsubConv()
        unsubMachines()
      }
    },
    renderIcon: (link) => {
      const rec = record(link.conversationId)
      if (!rec) triggerPassiveRemoteFetch(link)
      return rec ? (
        <ConversationAgentGlyph conversation={rec} className="flex size-full" />
      ) : (
        <MessageSquareOffIcon className="block size-full" />
      )
    },
    open: (link) => {
      void openSessionLink(link, {
        record,
        ensureRemoteRecord: (machineId, id) =>
          conversations.ensureRemoteConversationSummary
            ? conversations.ensureRemoteConversationSummary(machineId, id)
            : Promise.resolve(null),
        findRound: (id, roundId) =>
          conversations.findRoundNumber
            ? conversations.findRoundNumber(id, roundId)
            : Promise.reject(new Error("round numbers are unavailable")),
        openConversation: (rec) => openConversation(ctx, rec),
        requestRoundJump: (id, roundId) => requestRoundJump(id, roundId),
        notFound: (what) => toast.error(_t(what === "session" ? "sessionLink.notFound" : "sessionLink.roundNotFound")),
        failed: (message, what) =>
          toast.error(_t(what === "session" ? "sessionLink.lookupFailed" : "sessionLink.roundLookupFailed", { error: message })),
      })
    },
  }
}

/** 对话面板用：语言变了换一份；会话目录、轮次号变了 token 经 subscribe 自己重读字。 */
export function useSessionLinks(ctx: Context, conversations: ConversationService, _t: TFunction): AgentSessionLinks {
  return React.useMemo(() => createSessionLinks(ctx, conversations, _t), [ctx, conversations, _t])
}
