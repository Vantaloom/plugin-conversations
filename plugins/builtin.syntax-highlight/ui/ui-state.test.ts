import assert from "node:assert/strict"
import test from "node:test"

import { SYNTAX_THEMES } from "./themes"
import { decodeSyntaxState, encodeSyntaxState, SYNTAX_THEME_KEY, syntaxUiStateBinding } from "./ui-state"

test("syntax colours migrate from the old backend plugin config first, then from localStorage", async () => {
  const local = JSON.stringify({ themeId: "nord" })
  const fromBackend = syntaxUiStateBinding(async () => JSON.stringify({ themeId: "github" }))
  const entries = await fromBackend.legacy!.read(() => local)
  assert.equal((entries[SYNTAX_THEME_KEY] as { themeId: string }).themeId, "github")

  const onlyLocal = syntaxUiStateBinding(async () => "{}")
  const localEntries = await onlyLocal.legacy!.read((k) => (k === "vtl.v3.syntax-highlight.v1" ? local : null))
  assert.equal((localEntries[SYNTAX_THEME_KEY] as { themeId: string }).themeId, "nord")

  assert.deepEqual(await onlyLocal.legacy!.read(() => null), {})
  assert.equal(onlyLocal.namespace, "builtin.syntax-highlight")
})

test("syntax state decodes defensively and round-trips", () => {
  const state = decodeSyntaxState({ themeId: "custom", customDark: { keyword: "#123456" } })
  assert.equal(state.themeId, "custom")
  assert.equal(state.customDark.keyword, "#123456")
  assert.equal(state.customDark.plain, SYNTAX_THEMES.vantaloom.dark.plain)
  assert.deepEqual(decodeSyntaxState(encodeSyntaxState(state)), state)
  assert.equal(decodeSyntaxState("garbage").themeId, "vantaloom")
})
