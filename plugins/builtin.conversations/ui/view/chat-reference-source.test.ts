// L58 平权：输入框「@」引用会话时，工程里的会话和普通会话一样列出来、一样能搜到。

import assert from "node:assert/strict"
import test from "node:test"

import type { Context } from "@vantaloom/workbench-kernel"

import { chatReferenceSource } from "./chat-reference-source"

const records = [
  { id: "c-loose", title: "普通会话", updatedAt: 3 },
  { id: "c-proj", title: "工程里的会话", projectId: "proj-1", projectTitle: "重构", updatedAt: 2 },
  { id: "c-me", title: "我自己", updatedAt: 1 },
]

const ctx = { conversations: { list: () => records } } as unknown as Context

test("project sessions are offered like any other session", () => {
  const source = chatReferenceSource(ctx)
  const recent = source.search("", { conversationId: "c-me" }) as { id: string }[]
  assert.deepEqual(recent.map((i) => i.id), ["chat:c-loose", "chat:c-proj"])
  const found = source.search("工程里", { conversationId: "c-me" }) as { id: string }[]
  assert.deepEqual(found.map((i) => i.id), ["chat:c-proj"])
})
