// 对话面板拼装层：把对话流与输入框经扩展点拼在一起。
// 它不再直接认识任何具体实现，只经扩展点要东西：
//   · 数据：会话数据服务 `conversations`（useConversation / useConversations）；
//   · 顶栏 / 对话流 / 输入框 / 标签页区：各自的缝（默认实现由各自的插件提供）；
//   · 模型 / 思考强度：贡献列表 CONVERSATION_LISTS.models / efforts；
//   · 回复的头像与名字颜色：贡献列表 CONVERSATION_LISTS.identity（取第一个）；
//   · 「在侧边打开」：发 Cordis 事件 CONVERSATION_EVENTS.*，由标签页 / 右侧卡片的插件接。

import * as React from "react"

import { toast } from "@vantaloom/ui/components/sonner"
import { Slot, useContributions, useWorkbench } from "@vantaloom/workbench-kernel"

import { RollbackDialog } from "./rollback-dialog"
import { useComposerLocked } from "./composer-locked"
import {
  forkAndOpen,
  useConversation,
  useConversationArtifacts,
  useConversations,
} from "../modules/conversation-data/api"
import type { AgentInputAttachment } from "../modules/composer/api"
import {
  type AgentConversationFlowEvent,
  type AgentConversationFlowFile,
  type AgentConversationFlowRowActions,
  type FlowIdentity,
  FlowIdentityContext,
  type FlowLocation,
  FlowLocationContext,
  FlowRowActionsContext,
  type FlowSideActions,
  FlowSideActionsContext,
  LazyRoundLoaderContext,
} from "../modules/conversation-flow/api"
import type { FlowRollbackAction } from "../modules/conversation-flow/api"
import { FLOW_ROW_ACTIONS, type FlowRowActionEntry } from "../modules/conversation-flow/extension-points"
import { useComposerDraft, useSessionFiles } from "../../../builtin.session-files/ui/modules/session-files/api"
import { useSelectionQuoteTarget } from "@vantaloom/plugin-sdk/shared/context-menu-host"
import { useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"
import { PanelLoadingState } from "@vantaloom/plugin-sdk/shared/loading-state"

import {
  createReadingStore,
  queueComposerInsertIfUnmounted,
  useComposerDraftSync,
  useComposerState,
  useConversationComposerCatalog,
} from "./composer-session-store"
import {
  type ComposerSlotContext,
  CONVERSATION_EVENTS,
  CONVERSATION_LISTS,
  CONVERSATION_SLOTS,
  type ConversationIdentityEntry,
  type ConversationPaneProps,
  type FlowNavigator,
  type FlowOverlayContext,
  type FlowFooterContext,
  type LocalImageLoaderEntry,
  type RollbackActionEntry,
} from "../modules/conversation/extension-points"
import {
  ConversationFaultIsolationCard,
  ConversationForkRunningCard,
} from "./fault-and-fork-cards"
import { NS } from "./i18n"
import {
  AgentConversationPanel,
  type AgentConversationPanelHandle,
} from "./legacy-parts/agent-conversation-panel"
import { retryFailedRound, sendAttachments } from "./retry-failed-round"
import { DefaultConversationView, EmptyConversationStageView } from "./split-stage-layout"
import { useConversationDeliverableContext } from "./use-deliverable-context"
import { TRACE_EVENTS } from "../../../builtin.companion-trace/ui/modules/companion-trace/extension-points"

export { DefaultConversationView, EmptyConversationStageView, queueComposerInsertIfUnmounted }

export function DefaultConversationPanel(pane: ConversationPaneProps) {
  const ctx = useWorkbench()
  const _t = useT(NS)
  const conversations = useConversations()
  const id = pane.conversation.id
  const snapshot = useConversation(id)
  const parentId = pane.compact && pane.groupId && pane.groupId !== id ? pane.groupId : id
  const parentSnapshot = useConversation(parentId)
  const parentDraft = useComposerDraft(parentId)
  const requestRoundEvents = React.useCallback(
    (roundId: string) => conversations.requestRoundEvents?.(id, roundId),
    [conversations, id]
  )
  const loadEarlier = React.useCallback(
    () => conversations.loadEarlierRounds?.(id),
    [conversations, id]
  )
  const loadLater = React.useCallback(
    () => conversations.loadLaterRounds?.(id),
    [conversations, id]
  )

  const { models, efforts, permissionModes, commandProviders, defaultPermissionModeId } =
    useConversationComposerCatalog(id)
  const inheritedCompactModelId = pane.compact
    ? (
        parentDraft?.options.modelId ||
        parentSnapshot.record.activeModelId ||
        snapshot.record.activeModelId ||
        ""
      ).trim()
    : ""
  const [composer, setComposer] = useComposerState(
    id,
    pane.compact ? inheritedCompactModelId : (snapshot.record.activeModelId ?? ""),
    snapshot.record.activeEffort || (efforts[0]?.id ?? ""),
    defaultPermissionModeId
  )
  const normalizeEffort = React.useCallback(
    (raw?: string): string | undefined => {
      if (pane.compact) return undefined
      const clean = (raw ?? "").trim()
      if (!clean || clean === "default") return undefined
      return clean
    },
    [pane.compact]
  )
  const panelRef = React.useRef<AgentConversationPanelHandle>(null)

  const anchorEventIds = React.useMemo(
    () => new Set(snapshot.events.filter((event) => event.kind === "user").map((event) => event.id)),
    [snapshot.events]
  )

  const openFile = React.useCallback(
    (file: AgentConversationFlowFile) => {
      ctx.emit(file.kind === "diff" ? CONVERSATION_EVENTS.openDiff : CONVERSATION_EVENTS.openFile, pane.groupId, file)
    },
    [ctx, pane.groupId]
  )

  // 只读查看（标签页参数）或会话本身只读（外部智能体子代理的转写）：不显示输入框。
  const readOnly = Boolean(pane.readOnly || snapshot.record.readOnly || pane.conversation.readOnly)
  const conversationTitle = snapshot.record.title || pane.conversation.title
  const fallbackModelHint = React.useMemo(() => {
    const raw = (snapshot.record.activeModelId || composer.modelId || "").trim()
    if (!raw) return undefined
    const sep = raw.indexOf("::")
    return (sep >= 0 ? raw.slice(sep + 2) : raw).trim() || undefined
  }, [composer.modelId, snapshot.record.activeModelId])
  const identityEntry = useContributions<ConversationIdentityEntry>(CONVERSATION_LISTS.identity)[0]
  const rollbackEntries = useContributions<RollbackActionEntry>(CONVERSATION_LISTS.rollbackActions)
  const composerLocked = useComposerLocked(pane.conversation.id)
  const identity = React.useMemo<FlowIdentity | null>(
    () =>
      identityEntry
        ? {
            name: conversationTitle,
            defaultModelLabel: fallbackModelHint,
            hue: identityEntry.hue(id),
            renderAvatar: ({ size, animate }) => identityEntry.renderAvatar(id, { size, animate }),
            renderPeerAvatar: (peerId, { size }) => identityEntry.renderAvatar(peerId, { size }),
            peerHue: (peerId) => identityEntry.hue(peerId),
          }
        : null,
    [conversationTitle, fallbackModelHint, id, identityEntry]
  )

  const sideActions = React.useMemo<FlowSideActions>(
    () => ({
      openCommand: (event: AgentConversationFlowEvent) =>
        ctx.emit(CONVERSATION_EVENTS.openCommand, { groupId: pane.groupId, event }),
      openFolder: (path: string) => ctx.emit(CONVERSATION_EVENTS.openFolder, pane.groupId, path),
      openTrace: (event: AgentConversationFlowEvent) => ctx.emit(TRACE_EVENTS.reveal, pane.conversation.id, event.id),
    }),
    [ctx, pane.groupId, pane.conversation.id]
  )

  const location = React.useMemo<FlowLocation>(
    () => ({ conversationId: pane.conversation.id, groupId: pane.groupId }),
    [pane.conversation.id, pane.groupId]
  )

  const rootRef = React.useRef<HTMLDivElement>(null)
  const composerTargetId = pane.composerId ?? pane.groupId
  const quoteToComposer = React.useCallback(
    (text: string) => {
      const quoted = text.trim().split("\n").map((line) => `> ${line}`).join("\n")
      if (!quoted) return
      ctx.emit(CONVERSATION_EVENTS.insertIntoComposer, composerTargetId, `${quoted}\n`)
    },
    [composerTargetId, ctx]
  )
  useSelectionQuoteTarget(rootRef, quoteToComposer)

  const rowActionEntries = useContributions<FlowRowActionEntry>(FLOW_ROW_ACTIONS)
  const rowActions = React.useMemo<AgentConversationFlowRowActions>(
    () => (event, selection) => {
      const context = { groupId: pane.groupId, event, selection }
      return rowActionEntries
        .filter((action) => !action.visible || action.visible(context))
        .map((action) => ({
          id: action.id,
          group: action.group,
          icon: action.icon,
          label: action.label(context),
          disabled: action.disabled?.(context),
          onSelect: () => action.run(context),
        }))
    },
    [rowActionEntries, pane.groupId]
  )

  const sessionFiles = useSessionFiles()
  const localImageLoaders = useContributions<LocalImageLoaderEntry>(CONVERSATION_LISTS.localImageLoaders)
  const draft = useComposerDraft(id)
  const artifacts = useConversationArtifacts(id)
  const deliverable = useConversationDeliverableContext({
    id,
    groupId: pane.groupId,
    ctx,
    conversations,
    sessionFiles,
    artifacts,
    localImageLoaders,
    t: _t,
  })
  const retryingRef = React.useRef(false)

  const { draftRev, handleDraftChange, restoreMessageAndFocus, removeAutoDraft, hasDraftContent } = useComposerDraftSync({
    id,
    composerTargetId,
    compact: pane.compact,
    rootRef,
  })

  // 回退菜单：贡献的动作按顺序绑到这个会话上；智能体在干活时只有声明了 allowWhileRunning 的能用。
  const [rollbackTarget, setRollbackTarget] = React.useState<AgentConversationFlowEvent | null>(null)
  const translateLabel = useTranslateLabel()
  const rollbackActions = React.useMemo<FlowRollbackAction[]>(
    () =>
      [...rollbackEntries]
        .sort((a, b) => (a.order ?? 100) - (b.order ?? 100))
        .map((entry) => ({
          id: entry.id,
          label: translateLabel(entry.label),
          icon: entry.icon,
          disabledReason: snapshot.running && !entry.allowWhileRunning ? _t("rollback.stopFirst") : undefined,
          run: (event) => {
            // 回退的那条要写回输入框：输入框里还有东西就先不回退，免得盖掉。
            if (hasDraftContent()) {
              toast.info(_t("rollback.clearComposerFirst"))
              return
            }
            entry
              .run({ conversationId: id, event, restoreDraft: restoreMessageAndFocus, openPreview: () => setRollbackTarget(event) })
              .then(() => ctx.shell.record("conversation", `回退 · ${translateLabel(entry.label)}`))
              .catch((err: unknown) =>
                toast.error(_t("rollback.failed", { error: err instanceof Error ? err.message : String(err) }))
              )
          },
        })),
    [rollbackEntries, snapshot.running, id, restoreMessageAndFocus, hasDraftContent, ctx.shell, translateLabel, _t]
  )

  const slotContext = React.useMemo<ComposerSlotContext>(
    () => ({ ...pane, running: snapshot.running }),
    [pane, snapshot.running]
  )

  const reading = React.useState(createReadingStore)[0]
  const [gutterRequests, setGutterRequests] = React.useState(0)
  const navigator = React.useMemo<FlowNavigator>(
    () => ({
      getReading: reading.get,
      subscribeReading: reading.subscribe,
      jumpTo: (eventId) => panelRef.current?.scrollToReading(eventId),
      scrollBy: (dy) => panelRef.current?.scrollBy(dy),
      reserveGutter: () => {
        setGutterRequests((count) => count + 1)
        let released = false
        return () => {
          if (released) return
          released = true
          setGutterRequests((count) => count - 1)
        }
      },
    }),
    [reading]
  )
  const footerContext = React.useMemo<FlowFooterContext>(
    () => ({ conversationId: id, running: snapshot.running, deliverable }),
    [id, snapshot.running, deliverable]
  )
  const overlayContext = React.useMemo<FlowOverlayContext>(
    () => ({ ...pane, navigator }),
    [pane, navigator]
  )

  return (
    <LazyRoundLoaderContext.Provider value={requestRoundEvents}>
      <FlowSideActionsContext.Provider value={sideActions}><FlowLocationContext.Provider value={location}>
        <FlowRowActionsContext.Provider value={rowActions}>
          <FlowIdentityContext.Provider value={identity}>
            <RollbackDialog key={id} conversationId={id} target={rollbackTarget}
              close={() => setRollbackTarget(null)}
              removeAutoDraft={removeAutoDraft} restoreDraft={restoreMessageAndFocus} hasDraft={hasDraftContent} />
            <div ref={rootRef} className="relative flex size-full min-h-0 min-w-0 flex-col">
              <div className="min-h-0 flex-1">
                {snapshot.record.forkStatus === "running" ? (
                  <ConversationForkRunningCard
                    pct={snapshot.record.forkProgressPct ?? 12}
                    stageLabel={snapshot.record.forkStageLabel}
                  />
                ) : snapshot.record.forkStatus === "failed" || snapshot.record.forkStatus === "corrupted" ? (
                  <ConversationFaultIsolationCard
                    conversationId={id}
                    canRetryFork={Boolean(snapshot.record.forkSpecJson) || snapshot.record.forkStatus === "failed"}
                    errorMessage={snapshot.record.forkErrorMessage}
                  />
                ) : (snapshot.status === "loading" || snapshot.status === "connecting") && snapshot.events.length === 0 ? (
                  <PanelLoadingState
                    label={_t("flow.loading")}
                    loaded={snapshot.loadedRounds}
                    total={snapshot.totalRounds}
                  />
                ) : (
                  <AgentConversationPanel
                    ref={panelRef}
                    flow={{
                      scrollRestoreKey: id,
                      events: snapshot.events,
                      hasEarlier: snapshot.hasEarlier,
                      loadingEarlier: snapshot.loadingEarlier,
                      onLoadEarlier: snapshot.hasEarlier ? loadEarlier : undefined,
                      hasMore: snapshot.hasMore,
                      loadingLater: snapshot.loadingLater,
                      onLoadLater: snapshot.hasMore ? loadLater : undefined,
                      runStartedAt: snapshot.runStartedAt,
                      readShellOutput: conversations.readShellOutput,
                      running: snapshot.running,
                      deliverable,
                      artifacts,
                      footer: (
                        <Slot<FlowFooterContext> id={CONVERSATION_SLOTS.flowFooter} context={footerContext} />
                      ),
                      onOpenFile: openFile,
                      anchorEventIds,
                      onActiveEventChange: reading.set,
                      arrowKeyNav: !pane.compact,
                      rollbackActions,
                      onRetry: () => {
                        if (snapshot.running || retryingRef.current) return
                        const retryModelId = (
                          pane.compact ? inheritedCompactModelId || composer.modelId : composer.modelId
                        ).trim()
                        retryingRef.current = true
                        void retryFailedRound({
                          conversationId: id,
                          events: snapshot.events,
                          modelId: retryModelId,
                          modeId: composer.permissionModeId,
                          effort: normalizeEffort(composer.effort),
                          rollbackContext: conversations.rollbackContext,
                          send: conversations.send,
                          onSelectModelRequired: () => toast.error(_t("composer.selectModelFirst")),
                          onRollbackFailed: (err) =>
                            toast.error(
                              _t("rollback.failed", { error: err instanceof Error ? err.message : String(err) })
                            ),
                          onRetried: () => ctx.shell.record("conversation", `重试 -> ${pane.conversation.title}`),
                        }).finally(() => {
                          retryingRef.current = false
                        })
                      },
                      onBranchAssistantMessage: (event) => {
                        const evIdx = snapshot.events.findIndex((e) => e.id === event.id)
                        let roundId: string | undefined
                        for (let i = evIdx >= 0 ? evIdx : snapshot.events.length - 1; i >= 0; i--) {
                          if (snapshot.events[i]?.kind === "user") {
                            roundId = snapshot.events[i]!.id
                            break
                          }
                        }
                        void forkAndOpen(ctx, id, { upToRoundId: roundId })
                        ctx.shell.record("conversation", "从这里 Fork 会话")
                      },
                    }}
                    composer={
                      readOnly
                        ? undefined
                        : {
                            composerDropId: pane.compact ? undefined : composerTargetId,
                            conversationId: id,
                            running: snapshot.running,
                            disabled: composerLocked,
                            models,
                            modelId: composer.modelId,
                            onModelChange: (modelId) => setComposer({ modelId }),
                            permissionModes,
                            permissionModeId: composer.permissionModeId,
                            onPermissionModeChange: (permissionModeId) =>
                              setComposer({ permissionModeId }),
                            effortOptions: pane.compact ? undefined : efforts,
                            selectedEffort: composer.effort,
                            onEffortChange: (effort) => setComposer({ effort }),
                            hideComposerOptions: pane.compact,
                            defaultValue: draft?.text ?? "",
                            onValueChange: handleDraftChange,
                            commandProviders,
                            uploadsEnabled: true,
                            attachments: draft?.attachments ?? NO_ATTACHMENTS,
                            onAttachmentsChange: (next) => sessionFiles.setDraftAttachments(id, next),
                            onAttachmentRemoved: (attachment) =>
                              sessionFiles.discardAttachment(id, attachment),
                            onRetryAttachment: (attachment) =>
                              sessionFiles.retryAttachment(id, attachment),
                            onSubmit: (payload) => {
                              const text = payload.value.trim()
                              const attachments = sendAttachments(payload.attachments)
                              if (!text && attachments.length === 0) return false
                              const resolvedModelId = (
                                pane.compact
                                  ? payload.modelId || inheritedCompactModelId || composer.modelId
                                  : payload.modelId ?? ""
                              ).trim()
                              if (!resolvedModelId) {
                                toast.error(_t("composer.selectModelFirst"))
                                return false
                              }
                              sessionFiles.clearDraft(id)
                              const effort = normalizeEffort(
                                payload.effort !== undefined ? payload.effort : composer.effort
                              )
                              conversations.send(id, text, {
                                modelId: resolvedModelId,
                                modeId: payload.permissionModeId ?? composer.permissionModeId,
                                ...(effort ? { effort } : {}),
                                ...(attachments.length > 0 ? { attachments } : {}),
                              })
                              ctx.shell.record("conversation", `发送 -> ${pane.conversation.title}`)
                            },
                            onStop: () => conversations.stop(id),
                            onSchedule: (payload) => {
                              const text = payload.value.trim()
                              const attachments = sendAttachments(payload.attachments)
                              if (!text && attachments.length === 0) return false
                              sessionFiles.clearDraft(id)
                              conversations.schedule(id, text, attachments)
                              ctx.shell.record("conversation", `条件发送 -> ${pane.conversation.title}`)
                            },
                            contextBar: pane.compact ? undefined : (
                              <Slot<ComposerSlotContext>
                                id={CONVERSATION_SLOTS.composerContextBar}
                                context={slotContext}
                              />
                            ),
                            cornerSlot: pane.compact ? undefined : (
                              <Slot<ComposerSlotContext>
                                id={CONVERSATION_SLOTS.composerCorner}
                                context={slotContext}
                              />
                            ),
                            toolbarExtras: (
                              <Slot<ComposerSlotContext>
                                id={CONVERSATION_SLOTS.composerToolbar}
                                context={slotContext}
                              />
                            ),
                          }
                    }
                    composerInstanceKey={`${id}:${draftRev}:${draft ? "ready" : "loading"}`}
                    composerDockPanel={
                      <Slot<ComposerSlotContext> id={CONVERSATION_SLOTS.composerDock} context={slotContext} />
                    }
                    flowGutter={gutterRequests > 0}
                    flowOverlay={
                      pane.compact ? undefined : (
                        <Slot<FlowOverlayContext> id={CONVERSATION_SLOTS.flowOverlay} context={overlayContext} />
                      )
                    }
                  />
                )}
              </div>
            </div>
          </FlowIdentityContext.Provider>
        </FlowRowActionsContext.Provider>
      </FlowLocationContext.Provider></FlowSideActionsContext.Provider>
    </LazyRoundLoaderContext.Provider>
  )
}

const NO_ATTACHMENTS: AgentInputAttachment[] = []
