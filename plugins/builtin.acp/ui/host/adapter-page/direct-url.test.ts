import { test } from "node:test"
import assert from "node:assert/strict"
import { claudeDirectPreview } from "./direct-url"

test("Claude 直连预览使用消息端点，仅显式 Chat 路径走转换", () => {
  for (const suffix of ["", "/", "/v1", "/v1/message", "/v1/messages", "/v1/messages?key=example"]) {
    assert.equal(claudeDirectPreview("https://example.invalid" + suffix), "Anthropic Messages · example.invalid/v1/messages")
  }
  assert.equal(claudeDirectPreview("https://example.invalid/v1/chat/completions?api-version=1"), "OpenAI Chat · example.invalid/v1/chat/completions")
  assert.equal(claudeDirectPreview("https://example.invalid/custom#"), "Anthropic Messages · example.invalid/custom")
})
