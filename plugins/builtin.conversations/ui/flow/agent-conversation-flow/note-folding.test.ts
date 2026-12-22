import assert from "node:assert/strict"
import { test } from "node:test"

import { isBackgroundWakeNote } from "./note-folding"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { MESSAGES, NS } from "../i18n"

registerMessages(NS, MESSAGES, "builtin.conversations")

type FlowEvent = {
  id: string
  kind: string
  title: string
  status?: string
  noteKind?: string
  noteEntries?: { kind?: string; body?: string }[]
  wakeAnchor?: boolean
}

function note(
  id: string,
  title: string,
  extra: Partial<FlowEvent> = {}
): FlowEvent {
  return { id, kind: "system-note", title, status: "done", ...extra }
}

function tool(id: string, title: string): FlowEvent {
  return { id, kind: "tool", title, status: "done" }
}

const wake = (event: FlowEvent) => isBackgroundWakeNote(event as never)

test("唤醒锚判据：noteKind、信箱 wakeAnchor 与存量标题都能识别", () => {
  assert.equal(wake(note("n1", "x", { noteKind: "bg-wake" })), true)
  assert.equal(wake(note("n2", "后台子代理结果送达 · 已自动唤醒")), true)
  assert.equal(wake(note("n3", "来自同伴", { noteKind: "mail", wakeAnchor: true })), true)
  assert.equal(wake(note("n4", "来自同伴", { noteKind: "mail", wakeAnchor: false })), false)
  assert.equal(wake(note("n5", "后台命令结果送达（1 项）")), false)
  assert.equal(wake(tool("t1", "go build")), false)
})
