import assert from "node:assert/strict"
import { describe, it } from "node:test"

import { parsePromptSegments } from "../../../builtin.conversations/ui/modules/composer/prompt-token-parse"
import {
  MODEL_COMMAND_ARG_PROVIDER,
  modelTokenLiteral,
  parseModelCommand,
  resolveModelRef,
  withModelCommand,
} from "./model-command"

const choices = [
  { id: "ch_1::deepseek-v4.1-flash-1017", name: "新建渠道 1:deepseek-v4.1-flash-1017" },
  { id: "ch_2::gpt-5.5", name: "OpenAI:GPT 5.5" },
]

describe("/model command", () => {
  it("writes a token the prompt parser renders as one model chip", () => {
    const literal = modelTokenLiteral(choices[0]!)
    assert.equal(literal, '/model:"新建渠道 1:deepseek-v4.1-flash-1017"')
    const segments = parsePromptSegments(literal)
    assert.equal(segments.length, 1)
    assert.deepEqual(segments[0], {
      type: "token",
      kind: "model",
      raw: literal,
      name: "新建渠道 1:deepseek-v4.1-flash-1017",
    })
    assert.equal(modelTokenLiteral({ id: "a b", name: 'x"y' }), "/model:a_b")
  })

  it("recognises only /model messages and says what is wrong with them", () => {
    assert.deepEqual(parseModelCommand(' /model:"OpenAI:GPT 5.5" '), { kind: "switch", ref: "OpenAI:GPT 5.5" })
    assert.deepEqual(parseModelCommand("/model gpt-5.5"), { kind: "switch", ref: "gpt-5.5" })
    assert.deepEqual(parseModelCommand("/model"), { kind: "usage" })
    assert.deepEqual(parseModelCommand('/model:"OpenAI:GPT 5.5" 然后继续'), { kind: "notAlone" })
    assert.equal(parseModelCommand("/models"), null)
    assert.equal(parseModelCommand("用 /model 切"), null)
  })

  it("resolves by name or id, case-insensitively", () => {
    assert.equal(resolveModelRef("openai:gpt 5.5", choices)?.id, "ch_2::gpt-5.5")
    assert.equal(resolveModelRef("CH_1::deepseek-v4.1-flash-1017", choices)?.id, "ch_1::deepseek-v4.1-flash-1017")
    assert.equal(resolveModelRef("claude", choices), undefined)
  })

  it("adds /model after the agent commands, hides the agent's own, and lists models as tokens", async () => {
    const providers = withModelCommand(
      {
        slash: () => [
          { id: "a", kind: "slash", insert: "/compact", display: "compact", group: "智能体命令" },
          { id: "b", kind: "slash", insert: "/model", display: "model", group: "智能体命令" },
          { id: "c", kind: "slash", insert: "/plan", display: "plan", group: "智能体命令" },
          { id: "d", kind: "slash", insert: "/x", display: "x", group: "别的" },
        ],
        slashArg: () => [{ id: "other", kind: "slash", insert: "/other", display: "other" }],
      },
      () => choices,
      { description: "切换本会话模型", group: "智能体命令" }
    )
    const all = await providers.slash!("")
    assert.deepEqual(
      all.map((i) => i.id),
      ["a", "c", "acp.model", "d"]
    )
    assert.deepEqual((await providers.slash!("mod")).map((i) => i.id), ["a", "c", "acp.model", "d"])
    assert.ok(!(await providers.slash!("zzz")).some((i) => i.id === "acp.model"))

    const models = await providers.slashArg!(MODEL_COMMAND_ARG_PROVIDER, "gpt")
    assert.deepEqual(
      models.map((i) => [i.insert, i.display]),
      [['/model:"OpenAI:GPT 5.5"', "OpenAI:GPT 5.5"]]
    )
    assert.deepEqual((await providers.slashArg!("other", "")).map((i) => i.id), ["other"])
  })

  it("offers no /model when the conversation has no model to pick", async () => {
    const providers = withModelCommand(undefined, () => [], { description: "切换本会话模型", group: "智能体命令" })
    assert.deepEqual(await providers.slash!(""), [])
  })
})
