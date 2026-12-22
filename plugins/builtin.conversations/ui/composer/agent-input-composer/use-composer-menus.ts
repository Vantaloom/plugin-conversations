import * as React from "react"

import { resolveSelectedComposerModel } from "./model-submit-gate"
import type {
  CaretContext,
  TokenEditorHandle,
} from "./token-editor"
import type {
  AgentInputOption,
  PromptCommandItem,
  PromptCommandProviders,
} from "./types"
import { useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../i18n"

export type CommandMenuState = {
  open: boolean
  items: PromptCommandItem[]
  activeIndex: number
  loading: boolean
  mode: "trigger" | "arg"
}

export function useComposerMenus({
  permissionModes,
  permissionModeId,
  defaultPermissionModeId,
  onPermissionModeChange,
  models,
  modelId,
  defaultModelId,
  onModelChange,
  onEffortChange,
  commandProviders,
  editorRef,
}: {
  permissionModes: AgentInputOption[]
  permissionModeId?: string
  defaultPermissionModeId?: string
  onPermissionModeChange?: (id: string, option: AgentInputOption) => void
  models: AgentInputOption[]
  modelId?: string
  defaultModelId?: string
  onModelChange?: (id: string, option: AgentInputOption) => void
  onEffortChange?: (id: string, option: AgentInputOption) => void
  commandProviders?: PromptCommandProviders
  editorRef: React.RefObject<TokenEditorHandle | null>
}) {
  const tl = useTranslateLabel()

  const [internalPermissionModeId, setInternalPermissionModeId] =
    React.useState(defaultPermissionModeId ?? permissionModes[0]?.id)
  const [internalModelId, setInternalModelId] = React.useState(defaultModelId)
  const currentPermissionModeId = permissionModeId ?? internalPermissionModeId
  const currentModelId = modelId ?? internalModelId

  const localizedPermissionModes = React.useMemo(
    () =>
      permissionModes.map((mode) => ({
        ...mode,
        label: typeof mode.label === "string" ? tl(mode.label, NS) : mode.label,
        description:
          typeof mode.description === "string"
            ? tl(mode.description, NS)
            : mode.description,
      })),
    [permissionModes, tl]
  )

  const currentPermissionMode =
    localizedPermissionModes.find(
      (mode) => mode.id === currentPermissionModeId
    ) ?? localizedPermissionModes[0]

  const visiblePermissionModes = React.useMemo(
    () =>
      localizedPermissionModes.filter(
        (mode) =>
          !mode.revealWhen ||
          mode.id === currentPermissionMode?.id ||
          mode.revealWhen.includes(currentPermissionMode?.id ?? "")
      ),
    [localizedPermissionModes, currentPermissionMode?.id]
  )

  const currentModel = resolveSelectedComposerModel(models, currentModelId)

  const noSelectableModel =
    models.length === 0 || models.every((model) => model.disabled)

  const handlePermissionModeChange = React.useCallback(
    (option: AgentInputOption) => {
      if (option.disabled) return
      if (permissionModeId === undefined) {
        setInternalPermissionModeId(option.id)
      }
      onPermissionModeChange?.(option.id, option)
    },
    [onPermissionModeChange, permissionModeId]
  )

  const handleModelChange = React.useCallback(
    (option: AgentInputOption) => {
      if (option.disabled) return
      if (modelId === undefined) {
        setInternalModelId(option.id)
      }
      onModelChange?.(option.id, option)
    },
    [modelId, onModelChange]
  )

  const handleEffortChange = React.useCallback(
    (option: AgentInputOption) => {
      if (option.disabled) return
      onEffortChange?.(option.id, option)
    },
    [onEffortChange]
  )

  const [commandMenu, setCommandMenu] =
    React.useState<CommandMenuState | null>(null)
  const commandMenuRef = React.useRef(commandMenu)
  commandMenuRef.current = commandMenu
  const commandProvidersRef = React.useRef(commandProviders)
  commandProvidersRef.current = commandProviders
  const menuDebounceRef = React.useRef<number | null>(null)
  const menuRequestSeqRef = React.useRef(0)
  const lastCaretCtxRef = React.useRef<CaretContext | null>(null)
  const argSessionRef = React.useRef<{
    providerId: string
    wordStart: number
    tokenRaw: string
    namespaceStart?: number
  } | null>(null)
  const pendingMenuFetchRef = React.useRef<{
    fetchItems: () => Promise<PromptCommandItem[]> | PromptCommandItem[]
    keepHeadOnly: boolean
  } | null>(null)
  const exactResolvingRef = React.useRef<number | null>(null)
  const suppressCaretPingRef = React.useRef(false)

  const closeCommandMenu = React.useCallback(() => {
    menuRequestSeqRef.current += 1
    exactResolvingRef.current = null
    if (menuDebounceRef.current != null) {
      window.clearTimeout(menuDebounceRef.current)
      menuDebounceRef.current = null
    }
    setCommandMenu((prev) => (prev === null ? prev : null))
  }, [])

  const resetCommandSession = React.useCallback(() => {
    argSessionRef.current = null
    closeCommandMenu()
  }, [closeCommandMenu])

  React.useEffect(() => {
    return () => {
      if (menuDebounceRef.current != null) {
        window.clearTimeout(menuDebounceRef.current)
      }
    }
  }, [])

  const runCommandProvider = React.useCallback(
    (
      fetchItems: () => Promise<PromptCommandItem[]> | PromptCommandItem[],
      opts: { mode: "trigger" | "arg"; keepHeadOnly: boolean }
    ) => {
      const seq = ++menuRequestSeqRef.current
      setCommandMenu((prev) => ({
        open: true,
        items: prev?.items ?? [],
        activeIndex: 0,
        loading: true,
        mode: opts.mode,
      }))
      if (menuDebounceRef.current != null) {
        window.clearTimeout(menuDebounceRef.current)
      }
      pendingMenuFetchRef.current = {
        fetchItems,
        keepHeadOnly: opts.keepHeadOnly,
      }
      menuDebounceRef.current = window.setTimeout(() => {
        menuDebounceRef.current = null
        pendingMenuFetchRef.current = null
        void (async () => {
          let items: PromptCommandItem[]
          try {
            items = await fetchItems()
          } catch {
            items = []
          }
          if (seq !== menuRequestSeqRef.current) return
          if (!opts.keepHeadOnly) {
            items = items.filter((item) => !item.headOnly)
          }
          setCommandMenu({
            open: true,
            items,
            activeIndex: 0,
            loading: false,
            mode: opts.mode,
          })
        })()
      }, 150)
    },
    []
  )

  const startNamespaceSession = React.useCallback(
    (item: PromptCommandItem, start: number) => {
      const providers = commandProvidersRef.current
      const providerId = item.argProviderId
      if (!providerId || !providers?.slashArg) return false
      const slashArg = providers.slashArg
      const wordStart = start + item.insert.length + 1
      argSessionRef.current = {
        providerId,
        wordStart,
        tokenRaw: item.insert,
        namespaceStart: start,
      }
      const editor = editorRef.current
      const caret = editor?.getCaretWord()?.caretOffset
      const initialQuery =
        editor && caret !== undefined && caret > wordStart
          ? editor.getPlainValue().slice(wordStart, caret)
          : ""
      runCommandProvider(() => slashArg(providerId, initialQuery), {
        mode: "arg",
        keepHeadOnly: true,
      })
      return true
    },
    [editorRef, runCommandProvider]
  )

  const handlePickCommandItem = React.useCallback(
    (item: PromptCommandItem) => {
      const editor = editorRef.current
      const providers = commandProvidersRef.current
      if (!editor) return
      const menu = commandMenuRef.current
      suppressCaretPingRef.current = true
      try {
        const session = argSessionRef.current
        if (menu?.mode === "arg" && session?.namespaceStart !== undefined) {
          const caret =
            editor.getCaretWord()?.caretOffset ?? editor.getPlainValue().length
          editor.replaceRange(
            session.namespaceStart,
            Math.max(caret, session.wordStart),
            item.insert,
            { tokenize: true }
          )
          argSessionRef.current = null
          closeCommandMenu()
          return
        }
        if (menu?.mode !== "arg" && item.namespace) {
          editor.replaceTriggerWith(`${item.insert} `, { tokenize: false })
          const caret = editor.getCaretWord()?.caretOffset
          if (
            caret === undefined ||
            !startNamespaceSession(item, caret - item.insert.length - 1)
          ) {
            closeCommandMenu()
          }
          return
        }
        if (menu?.mode === "arg") {
          editor.replaceTriggerWith(item.insert, { tokenize: false })
          argSessionRef.current = null
          closeCommandMenu()
          return
        }
        editor.replaceTriggerWith(item.insert, { tokenize: true })
        if (item.argProviderId && providers?.slashArg) {
          const caretWord = editor.getCaretWord()
          if (caretWord) {
            const providerId = item.argProviderId
            argSessionRef.current = {
              providerId,
              wordStart: caretWord.caretOffset,
              tokenRaw: item.insert,
            }
            runCommandProvider(
              () => providers.slashArg?.(providerId, "") ?? [],
              { mode: "arg", keepHeadOnly: true }
            )
            return
          }
        }
        closeCommandMenu()
      } finally {
        suppressCaretPingRef.current = false
        lastCaretCtxRef.current = null
      }
    },
    [closeCommandMenu, editorRef, runCommandProvider, startNamespaceSession]
  )

  const pickActiveCommandItem = React.useCallback(() => {
    const menu = commandMenuRef.current
    const pending = pendingMenuFetchRef.current
    if (!menu?.loading || !pending) {
      const item = menu?.items[menu.activeIndex]
      if (item) handlePickCommandItem(item)
      return
    }
    if (menuDebounceRef.current != null) {
      window.clearTimeout(menuDebounceRef.current)
      menuDebounceRef.current = null
    }
    pendingMenuFetchRef.current = null
    const seq = ++menuRequestSeqRef.current
    void (async () => {
      let items: PromptCommandItem[]
      try {
        items = await pending.fetchItems()
      } catch {
        items = []
      }
      if (seq !== menuRequestSeqRef.current) return
      if (!pending.keepHeadOnly) items = items.filter((item) => !item.headOnly)
      const first = items[0]
      if (first) {
        handlePickCommandItem(first)
      } else {
        setCommandMenu((prev) =>
          prev ? { ...prev, items, activeIndex: 0, loading: false } : prev
        )
      }
    })()
  }, [handlePickCommandItem])

  const handleCaretContextChange = React.useCallback(
    (ctx: CaretContext | null) => {
      if (suppressCaretPingRef.current) return
      const prev = lastCaretCtxRef.current
      lastCaretCtxRef.current = ctx
      const providers = commandProvidersRef.current
      if (!providers) return
      const editor = editorRef.current

      if (ctx) {
        argSessionRef.current = null
        exactResolvingRef.current = null
        if (ctx.trigger === "/" && providers.slash) {
          const slash = providers.slash
          const query = ctx.query
          const keepHeadOnly = ctx.atHead && !ctx.hasTextBefore
          runCommandProvider(() => slash(query), {
            mode: "trigger",
            keepHeadOnly,
          })
          return
        }
        if (ctx.trigger === "@" && providers.at) {
          const at = providers.at
          const query = ctx.query
          runCommandProvider(() => at(query), {
            mode: "trigger",
            keepHeadOnly: true,
          })
          return
        }
        closeCommandMenu()
        return
      }

      if (prev && editor && prev.query.length > 0) {
        const menu = commandMenuRef.current
        const typed = prev.trigger + prev.query
        const anchored = () => {
          const value = editor.getPlainValue()
          return (
            value.slice(prev.triggerOffset, prev.caretOffset) === typed &&
            value[prev.caretOffset] === " "
          )
        }
        const applyExact = (exact: PromptCommandItem) => {
          if (exact.namespace) {
            if (!startNamespaceSession(exact, prev.triggerOffset)) {
              closeCommandMenu()
            }
            return
          }
          suppressCaretPingRef.current = true
          try {
            editor.replaceRange(
              prev.triggerOffset,
              prev.caretOffset + 1,
              exact.insert,
              { tokenize: true }
            )
          } finally {
            suppressCaretPingRef.current = false
          }
          if (exact.argProviderId && providers.slashArg) {
            const slashArg = providers.slashArg
            const providerId = exact.argProviderId
            argSessionRef.current = {
              providerId,
              wordStart: prev.triggerOffset + exact.insert.length + 1,
              tokenRaw: exact.insert,
            }
            runCommandProvider(() => slashArg(providerId, ""), {
              mode: "arg",
              keepHeadOnly: true,
            })
          } else {
            closeCommandMenu()
          }
        }
        const caretOffset = editor.getCaretWord()?.caretOffset
        if (
          menu?.open &&
          menu.mode === "trigger" &&
          caretOffset === prev.caretOffset + 1 &&
          anchored()
        ) {
          if (!menu.loading) {
            const exact = menu.items.find((item) => item.insert === typed)
            if (exact) {
              applyExact(exact)
              return
            }
          } else {
            const fetchItems =
              prev.trigger === "/" ? providers.slash : providers.at
            if (fetchItems) {
              if (menuDebounceRef.current != null) {
                window.clearTimeout(menuDebounceRef.current)
                menuDebounceRef.current = null
              }
              pendingMenuFetchRef.current = null
              const seq = ++menuRequestSeqRef.current
              exactResolvingRef.current = seq
              const keepHeadOnly =
                prev.trigger === "@" || (prev.atHead && !prev.hasTextBefore)
              void (async () => {
                let items: PromptCommandItem[]
                try {
                  items = await fetchItems(prev.query)
                } catch {
                  items = []
                }
                if (exactResolvingRef.current === seq) {
                  exactResolvingRef.current = null
                }
                if (seq !== menuRequestSeqRef.current) return
                if (!anchored()) {
                  closeCommandMenu()
                  return
                }
                const exact = items
                  .filter((item) => keepHeadOnly || !item.headOnly)
                  .find((item) => item.insert === typed)
                if (!exact) {
                  closeCommandMenu()
                  return
                }
                if (
                  exact.namespace ||
                  editor.getCaretWord()?.caretOffset === prev.caretOffset + 1
                ) {
                  applyExact(exact)
                } else {
                  closeCommandMenu()
                }
              })()
              return
            }
          }
        }
      }

      const session = argSessionRef.current
      if (session && providers.slashArg && editor) {
        const slashArg = providers.slashArg
        const caretWord = editor.getCaretWord()
        const value = editor.getPlainValue()
        if (session.namespaceStart !== undefined) {
          const caret = caretWord?.caretOffset
          const anchorOk =
            value.slice(session.namespaceStart, session.wordStart) ===
            `${session.tokenRaw} `
          const argQuery =
            caret !== undefined && caret >= session.wordStart
              ? value.slice(session.wordStart, caret)
              : null
          if (anchorOk && argQuery !== null && !argQuery.includes("\n")) {
            runCommandProvider(() => slashArg(session.providerId, argQuery), {
              mode: "arg",
              keepHeadOnly: true,
            })
            return
          }
          argSessionRef.current = null
          closeCommandMenu()
          return
        }
        const anchorOk =
          value.slice(
            session.wordStart - 1 - session.tokenRaw.length,
            session.wordStart
          ) === `${session.tokenRaw} `
        if (caretWord && anchorOk && caretWord.startOffset === session.wordStart) {
          const argQuery = caretWord.word
          runCommandProvider(() => slashArg(session.providerId, argQuery), {
            mode: "arg",
            keepHeadOnly: true,
          })
          return
        }
        argSessionRef.current = null
      }
      if (exactResolvingRef.current !== null) return
      closeCommandMenu()
    },
    [closeCommandMenu, editorRef, runCommandProvider, startNamespaceSession]
  )

  const handleCommandMenuKeyDown = React.useCallback(
    (event: React.KeyboardEvent): boolean => {
      const menu = commandMenuRef.current
      if (!menu?.open || event.nativeEvent.isComposing) return false
      if (
        (event.key === "ArrowDown" || event.key === "ArrowUp") &&
        !event.shiftKey &&
        !event.altKey &&
        !event.ctrlKey &&
        !event.metaKey
      ) {
        event.preventDefault()
        const delta = event.key === "ArrowDown" ? 1 : -1
        setCommandMenu((prev) =>
          prev && prev.items.length > 0
            ? {
                ...prev,
                activeIndex:
                  (prev.activeIndex + delta + prev.items.length) %
                  prev.items.length,
              }
            : prev
        )
        return true
      }
      if (event.key === "Tab" && !event.shiftKey) {
        event.preventDefault()
        pickActiveCommandItem()
        return true
      }
      if (event.key === "Escape") {
        event.preventDefault()
        event.stopPropagation()
        event.nativeEvent.stopImmediatePropagation()
        resetCommandSession()
        return true
      }
      return false
    },
    [pickActiveCommandItem, resetCommandSession]
  )

  return {
    currentPermissionMode,
    visiblePermissionModes,
    currentModel,
    noSelectableModel,
    handlePermissionModeChange,
    handleModelChange,
    handleEffortChange,
    commandMenu,
    resetCommandSession,
    handlePickCommandItem,
    handleCaretContextChange,
    handleCommandMenuKeyDown,
  }
}
