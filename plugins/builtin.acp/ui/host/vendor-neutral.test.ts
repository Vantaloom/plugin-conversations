// 智能体宿主不认识具体的智能体：它们各自的插件经 ACP_AGENT_KINDS 登记自己。

import assert from "node:assert/strict"
import { readdirSync, readFileSync } from "node:fs"
import { join } from "node:path"
import test from "node:test"

const ROOT = join(import.meta.dirname, "..")

test("源码里没有具体智能体或适配器插件的 id", () => {
  const files = readdirSync(ROOT, { recursive: true, encoding: "utf8" }).filter((file) => /\.tsx?$/.test(file) && !/\.test\.|mock-/.test(file))
  assert.ok(files.length > 20)
  for (const file of files) {
    const code = readFileSync(join(ROOT, file), "utf8").replace(/\/\*[\s\S]*?\*\/|^\s*\/\/.*$/gm, "")
    assert.deepEqual(code.match(/["'](?:claude-code|codex|antigravity|builtin\.acp-[^"']*)["']/g), null, file)
  }
})
