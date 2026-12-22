import assert from "node:assert/strict"
import { test } from "node:test"

import { sessionNoticeOf, unwrapMailEnvelope } from "./mail-envelope"

test("回音通知：只取出对方最后回复的开头，给智能体的英文不要", () => {
  const text =
    '<session-notice from="conv-a" title="甲" state="finished">\n"甲" (conv-a), which you asked to hear back from, finished its turn at 16:48 and is idle now.\n' +
    "Its last reply begins: <last-reply>**PONG** 已完成</last-reply>\n</session-notice>\n" +
    'Read what it did with vantaloom_session_events (session_id: "conv-a"). This is an automated notice from Vantaloom.'
  assert.deepEqual(sessionNoticeOf(text), { state: "finished", from: "conv-a", title: "甲", reply: "**PONG** 已完成" })
})

test("回音通知没带回复（已删除 / 过期）：没有 reply；不是通知就是 undefined", () => {
  const deleted = '<session-notice from="conv-a" title="甲" state="deleted">\n"甲" was deleted; it will not answer.\n</session-notice>\nThis is an automated notice.'
  assert.deepEqual(sessionNoticeOf(deleted), { state: "deleted", from: "conv-a", title: "甲" })
  assert.equal(sessionNoticeOf('<message from="conv-b">\n你好\n</message>'), undefined)
  assert.equal(sessionNoticeOf("普通通知"), undefined)
})

test("跨会话来信：只留标签里的正文，属性给出发信会话", () => {
  const text =
    '<message from="conv-b" title="修 &quot;登录&quot; 页" agent="Claude Code">\n## 结论\n- 通过\n</message>\n' +
    'This message came from another Vantaloom session, not from your user. If it needs an answer, reply with vantaloom_session_send (session_id: "conv-b").'
  assert.deepEqual(unwrapMailEnvelope(text), {
    body: "## 结论\n- 通过",
    from: "conv-b",
    title: '修 "登录" 页',
    agent: "Claude Code",
  })
})

test("子代理来信（acp-host 的 <message from=…>）同样剥掉", () => {
  const text = '<message from="parent">\n再查一下\n</message>\nAnswer with send_message (to: "parent").'
  assert.deepEqual(unwrapMailEnvelope(text), { body: "再查一下", from: "parent" })
})

test("回音通知带状态；正文里出现的结束标签以最后一个为准", () => {
  const text =
    '<session-notice from="conv-a" title="甲" state="finished">\n"甲" finished. Its last reply begins: «写了 </session-notice> 字样»\n</session-notice>\nThis is an automated notice.'
  const env = unwrapMailEnvelope(text)
  assert.equal(env.state, "finished")
  assert.equal(env.body, '"甲" finished. Its last reply begins: «写了 </session-notice> 字样»')
})

test("不是信封的文字原样返回", () => {
  assert.deepEqual(unwrapMailEnvelope("  普通通知  "), { body: "普通通知" })
  assert.deepEqual(unwrapMailEnvelope("<message from=\"x\">没有结束标签"), { body: '<message from="x">没有结束标签' })
})
