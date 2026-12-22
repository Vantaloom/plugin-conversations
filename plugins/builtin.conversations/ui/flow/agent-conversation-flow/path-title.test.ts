// 工具行标题的路径压缩（展示层）。
//
// 要钉住的只有两件事：① 整串都是地址才压，掺了任何别的东西原样返回——认错的
// 代价是把一句人话压成它的最后一个词；② 原标题永远完整地留在 `full` 里。

import assert from "node:assert/strict"
import { test } from "node:test"

import { compactPathListTitle, parseMachineAddress } from "./path-title"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { MESSAGES, NS } from "../i18n"

registerMessages(NS, MESSAGES, "builtin.conversations")

test("单个 machine:// 文件地址：父目录 + 文件名，原文进 full", () => {
  const title =
    "machine://local/D:/Projects/Vantaloom-ui/apps/api/internal/loomnet/node.go"
  assert.deepEqual(compactPathListTitle(title), {
    text: "loomnet/node.go",
    full: title,
  })
})

test("多个地址：各取文件名，用顿号连接", () => {
  const title =
    "machine://local/D:/a/loomnet/node.go, machine://local/D:/a/server/collab_gate.go"
  assert.deepEqual(compactPathListTitle(title), {
    text: "node.go、collab_gate.go",
    full: title,
  })
})

test("超过三个：列前三个 + 等 N 个", () => {
  const title = [
    "machine://local/D:/a/one.go",
    "machine://local/D:/a/two.go",
    "machine://local/D:/a/three.go",
    "machine://local/D:/a/four.go",
    "machine://local/D:/a/five.go",
  ].join(", ")
  const result = compactPathListTitle(title)
  assert.equal(result.text, "one.go、two.go、three.go 等 5 个")
  assert.equal(result.full, title)
})

test("目录地址与远端机器 id：id 不出现在行内", () => {
  const title =
    "machine://local/C:/Temp, machine://33dec4b6ab7be92af6525c8a6bf0003b/C:/mcserver"
  assert.deepEqual(compactPathListTitle(title), {
    text: "Temp、mcserver",
    full: title,
  })
  assert.deepEqual(
    compactPathListTitle("machine://33dec4b6ab7be92af6525c8a6bf0003b/C:/mcserver/"),
    {
      text: "C:/mcserver",
      full: "machine://33dec4b6ab7be92af6525c8a6bf0003b/C:/mcserver/",
    }
  )
})

test("其它盘与裸路径也认", () => {
  assert.equal(compactPathListTitle("draft://notes/plan.md").text, "notes/plan.md")
  assert.equal(compactPathListTitle("temp://outputs/").text, "outputs")
  assert.equal(
    compactPathListTitle("D:\\Projects\\app\\main.go").text,
    "app/main.go"
  )
  assert.equal(compactPathListTitle("/home/u/app/main.go").text, "app/main.go")
})

test("不是纯地址列表：一个字都不动", () => {
  for (const title of [
    "在 3 个文件中搜索 foo",
    "machine://local/D:/a/one.go 的第 10–40 行",
    "machine://local/D:/a/one.go, 以及别的",
    "pnpm --filter vantaloom-app typecheck",
    "https://example.com/docs/guide",
    "",
    "   ",
  ]) {
    assert.deepEqual(compactPathListTitle(title), { text: title })
  }
  assert.deepEqual(compactPathListTitle(undefined), { text: "" })
})

test("没有可省前缀的单个地址：不算压缩", () => {
  assert.deepEqual(compactPathListTitle("draft://"), { text: "draft://" })
})

// ── 正文里的 machine:// 地址 ──

test("32 位机器 id 的 machine:// 地址：拆出路径", () => {
  assert.deepEqual(
    parseMachineAddress("machine://33dec4b6ab7be92af6525c8a6bf0003b/C:/mcserver"),
    { machineId: "33dec4b6ab7be92af6525c8a6bf0003b", path: "C:/mcserver" }
  )
  assert.deepEqual(
    parseMachineAddress("machine://33DEC4B6AB7BE92AF6525C8A6BF0003B/home/me/app/main.go"),
    { machineId: "33dec4b6ab7be92af6525c8a6bf0003b", path: "home/me/app/main.go" }
  )
})

test("不是这个形状的一概不认：local、别的协议、掺了别的字、带空白", () => {
  for (const text of [
    "machine://local/D:/Projects/app",
    "draft://33dec4b6ab7be92af6525c8a6bf0003b/a.txt",
    "见 machine://33dec4b6ab7be92af6525c8a6bf0003b/C:/mcserver",
    "machine://33dec4b6ab7be92af6525c8a6bf0003b/C:/my server/a.txt",
    "machine://33dec4b6ab7be92af6525c8a6bf0003b/",
    "machine://33dec4b6ab7be92af6525c8a6bf0003/C:/x",
    "C:/mcserver",
  ]) {
    assert.equal(parseMachineAddress(text), null, text)
  }
})
