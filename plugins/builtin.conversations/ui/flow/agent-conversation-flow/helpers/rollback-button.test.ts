import assert from "node:assert/strict"
import { test } from "node:test"

import { resolveInlineRollbackMode } from "./rollback-button.ts"

test("没有可回退的不给按钮，一项直接按住，几项弹菜单", () => {
  assert.equal(resolveInlineRollbackMode(false, 1), "none")
  assert.equal(resolveInlineRollbackMode(true, 0), "none")
  assert.equal(resolveInlineRollbackMode(true, 1), "direct-hold")
  assert.equal(resolveInlineRollbackMode(true, 2), "menu-hold")
})
