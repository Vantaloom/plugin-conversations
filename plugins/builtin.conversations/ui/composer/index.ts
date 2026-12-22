// 输入框插件：作为缝 CONVERSATION_SEAMS.composer 的默认实现，并向拖拽引擎登记输入框引用落点。
// 输入框上方的芯片条、右上角的浮层、工具栏附加按钮都是插槽（CONVERSATION_SLOTS.composer*），由别的插件放。

import * as React from "react"
import type { Context } from "@vantaloom/workbench-kernel"

import { CONVERSATION_SEAMS } from "../modules/conversation/extension-points"
import { DROP_TARGETS } from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"
import { useCoreSettingsState } from "@vantaloom/plugin-sdk/plugins/settings/api"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"

import { AgentInputComposer, type AgentInputComposerProps } from "./agent-input-composer"
import { composerDropTarget } from "./agent-input-composer/composer-drop-overlay"
import { MESSAGES, NS } from "./i18n"

function SettingsAwareComposer(props: AgentInputComposerProps) {
  const { general } = useCoreSettingsState()
  const sendKeyMode =
    props.sendKeyMode ?? (general.sendKeyMode === "mod_enter" ? "mod-enter" : "enter")
  return React.createElement(AgentInputComposer, { ...props, sendKeyMode })
}

export const inject = ["ui", "coreSettings"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  ctx.ui.defineSeam(CONVERSATION_SEAMS.composer, SettingsAwareComposer)
  ctx.ui.contribute(DROP_TARGETS, composerDropTarget(ctx))
}
