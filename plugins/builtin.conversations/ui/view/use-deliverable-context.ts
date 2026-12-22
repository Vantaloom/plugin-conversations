import * as React from "react"

import { toast } from "@vantaloom/ui/components/sonner"
import type { Context } from "@vantaloom/workbench-kernel"

import type {
  ArtifactContentState,
  ConversationArtifact,
  ConversationService,
} from "../modules/conversation-data/api"
import type { AgentDeliverableContext } from "../modules/conversation-flow/api"
import type { SessionFilesService } from "../../../builtin.session-files/ui/modules/session-files/api"

import { CONVERSATION_EVENTS, type LocalImageLoaderEntry } from "../modules/conversation/extension-points"
import { useSessionLinks } from "./session-links"

const NO_ARTIFACT_CONTENT: ArtifactContentState = Object.freeze({ loading: false })

export function useConversationDeliverableContext(params: {
  id: string
  groupId: string
  ctx: Context
  conversations: ConversationService
  sessionFiles: SessionFilesService
  artifacts: readonly ConversationArtifact[]
  localImageLoaders: readonly LocalImageLoaderEntry[]
  t: (key: string, vars?: Record<string, string | number>) => string
}): AgentDeliverableContext {
  const { id, groupId, ctx, conversations, sessionFiles, artifacts, localImageLoaders, t: _t } = params
  const localImageLoadersRef = React.useRef(localImageLoaders)
  localImageLoadersRef.current = localImageLoaders

  const previewCacheRef = React.useRef<Map<string, Promise<string>>>(new Map())
  const previewObjectUrlsRef = React.useRef<Set<string>>(new Set())
  React.useEffect(() => {
    const cache = previewCacheRef.current
    const urls = previewObjectUrlsRef.current
    return () => {
      cache.clear()
      for (const u of urls) {
        if (u.startsWith("blob:")) {
          URL.revokeObjectURL(u)
        }
      }
      urls.clear()
    }
  }, [id])

  const artifactsRef = React.useRef(artifacts)
  artifactsRef.current = artifacts
  const sessionLinks = useSessionLinks(ctx, conversations, _t)

  return React.useMemo<AgentDeliverableContext>(
    () => ({
      sessionLinks,
      onOpenFileRef: (ref) => ctx.emit(CONVERSATION_EVENTS.openFileRef, groupId, ref),
      onRevealFileRef: (ref) => ctx.emit(CONVERSATION_EVENTS.revealFileRef, groupId, ref),
      onOpenArtifact: (artifact) => ctx.emit(CONVERSATION_EVENTS.openArtifact, groupId, artifact),
      onRevealArtifact: (artifactId) => {
        const source = artifactsRef.current.find((artifact) => artifact.id === artifactId)?.sourcePath
        if (!source) {
          toast.error(_t("artifact.noSource"))
          return
        }
        ctx.emit(CONVERSATION_EVENTS.revealFileRef, groupId, { path: source })
      },
      artifactContent: (artifactId) => conversations.artifactContent?.(artifactId, id) ?? NO_ARTIFACT_CONTENT,
      subscribeArtifactContent: (listener) => conversations.subscribe(listener),
      loadImageSrc: (target: string) => {
        const key = `${id}|${target}`
        let pending = previewCacheRef.current.get(key)
        if (!pending) {
          const rememberUrl = (url: string) => {
            if (url.startsWith("blob:")) {
              previewObjectUrlsRef.current.add(url)
            }
            return url
          }
          const loadFromLoaders = async (): Promise<string> => {
            for (const loader of localImageLoadersRef.current) {
              const found = await loader.load(id, target)
              if (found) return rememberUrl(found)
            }
            throw new Error(`image not found: ${target}`)
          }
          const name = target.split(/[\\/]/).pop() ?? target
          const tryDownloadsFirst =
            (!target.includes("/") && !target.includes("\\") && !/^file:/i.test(target)) ||
            /[\\/]downloads[\\/][^\\/]+$/i.test(target)
          pending = tryDownloadsFirst
            ? sessionFiles.readDownloadUrl(id, name).then(rememberUrl, () => loadFromLoaders())
            : loadFromLoaders().catch(() => sessionFiles.readDownloadUrl(id, name).then(rememberUrl))
          previewCacheRef.current.set(key, pending)
          pending.catch(() => previewCacheRef.current.delete(key))
        }
        return pending
      },
    }),
    [id, sessionFiles, ctx, groupId, conversations, _t, sessionLinks]
  )
}
