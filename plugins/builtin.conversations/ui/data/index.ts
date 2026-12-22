import type { Context } from "@vantaloom/workbench-kernel"
import { CheckIcon, MessageSquareTextIcon, ShieldOffIcon, ZapIcon } from "lucide-react"

import {
  type ComposerOptionEntry,
  CONVERSATION_LISTS,
  type PermissionModeEntry,
} from "../modules/conversation/extension-points"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"

import { CONVERSATIONS_SERVICE } from "../modules/conversation-data/api"
import { composerModelsPlugin } from "./composer-models"
import { MESSAGES, NS } from "./i18n"
import { LiveConversationService } from "./service/conversation-service"
import { msgText } from "./service/proto-mappers"

const EFFORTS: ComposerOptionEntry[] = [
  {
    id: "default",
    get label() {
      return msgText("effort.default")
    },
    order: 10,
  },
  {
    id: "low",
    get label() {
      return msgText("effort.low")
    },
    order: 20,
  },
  {
    id: "medium",
    get label() {
      return msgText("effort.medium")
    },
    order: 30,
  },
  {
    id: "high",
    get label() {
      return msgText("effort.high")
    },
    order: 40,
  },
]

const PERMISSION_MODES: PermissionModeEntry[] = [
  {
    id: "acceptEdits",
    get label() {
      return msgText("permission.approval")
    },
    order: 10,
    icon: CheckIcon,
    isDefault: true,
  },
  {
    id: "auto",
    get label() {
      return msgText("permission.auto")
    },
    order: 20,
    icon: ZapIcon,
    tone: "warning",
  },
  {
    id: "unrestricted",
    get label() {
      return msgText("permission.danger")
    },
    order: 30,
    icon: ShieldOffIcon,
    tone: "danger",
  },
]

export const inject = ["shell", "ui", "backend", "machines"]
export const provides = [CONVERSATIONS_SERVICE]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  new LiveConversationService(ctx)
  ctx.plugin(composerModelsPlugin)
  for (const effort of EFFORTS) ctx.ui.contribute<ComposerOptionEntry>(CONVERSATION_LISTS.efforts, effort)
  for (const mode of PERMISSION_MODES) {
    ctx.ui.contribute<PermissionModeEntry>(CONVERSATION_LISTS.permissionModes, mode)
  }
}
