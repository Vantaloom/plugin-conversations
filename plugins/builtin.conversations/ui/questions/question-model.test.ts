import assert from "node:assert/strict"
import { test } from "node:test"

import { registerMessages, setLocale } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "./i18n"
import { type AgentQuestion, manyQuestionsText } from "./question-model"

test("一次问好几题：没写总说明就按界面语言写几个问题", () => {
  const unregister = registerMessages(NS, MESSAGES)
  const ask = (message: string): AgentQuestion => ({
    id: "el-1", message, status: "pending",
    questions: [{ id: "q1", question: "用哪个？", allowCustom: true }, { id: "q2", question: "放哪里？", allowCustom: true }],
  })
  try {
    setLocale("zh")
    assert.equal(manyQuestionsText(ask("")), "2 个问题")
    assert.equal(manyQuestionsText(ask("发布前确认两件事")), "发布前确认两件事")
    setLocale("en")
    assert.equal(manyQuestionsText(ask("")), "2 questions")
  } finally {
    setLocale("zh")
    unregister()
  }
})
