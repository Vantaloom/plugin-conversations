import assert from "node:assert/strict"
import { test } from "node:test"

import { registerMessages, setLocale } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "./i18n"
import { type AgentQuestion, manyQuestionsText, pendingQuestions, questionOf } from "./question-model"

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

test("旧轮、继承和终态事件里的 pending 不再出卡；插话和跨会话清单里的真问题保留", () => {
  const ask = (id: string) => ({
    id: `q-${id}`, kind: "question" as const, title: "用哪个？", status: "running" as const,
    question: { id, status: "pending", questions: [] },
  })
  const list = pendingQuestions([
    ask("old"), { kind: "user", id: "new", title: "新一轮" }, ask("first"),
    { kind: "user", id: "interjection", title: "插话", inRound: true }, ask("second"),
    { ...ask("done"), status: "done" }, { ...ask("failed"), status: "failed" }, { ...ask("copy"), forkInherited: true },
  ])
  assert.deepEqual(list.map(({ question }) => question.id), ["first", "second"])
  assert.equal(pendingQuestions([ask("live")]).length, 1)
  assert.equal(pendingQuestions([ask("old"), { kind: "system-note", noteKind: "bg-wake", id: "wake", title: "" }]).length, 0)
  const done = { ...ask("done"), status: "done" as const, question: { ...ask("done").question, status: "answered" } }
  assert.equal(questionOf(done)?.status, "answered")
})
