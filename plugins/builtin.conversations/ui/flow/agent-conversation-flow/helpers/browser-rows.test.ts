// 浏览器工具（vantaloom_browser_*）的行：后端给「英文动词 对象」，界面换成用户的语言（规格 L19 U4）。

import assert from "node:assert/strict"
import { test } from "node:test"

import { registerMessages, setLocale } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "../../i18n"
import type { AgentConversationFlowEvent } from "../types"
import { browserCategoryAction } from "./category-actions-and-height"

const row = (title: string) => ({ id: "b1", kind: "browser", title }) as unknown as AgentConversationFlowEvent

test("浏览器行：动词换成用户的语言，对象原样", () => {
  const unreg = registerMessages(NS, MESSAGES, "builtin.conversations")
  setLocale("zh")
  try {
    const cases: Array<[string, string]> = [
      ["open example.com/docs", "打开 example.com/docs"],
      ["search vantaloom release notes", "搜索 vantaloom release notes"],
      ["inspect", "读取页面"],
      ["query button Save", "查找元素 button Save"],
      ["diff", "查看变化"],
      ["click @e12", "点击 @e12"],
      ['type @e3 "a@b.c"', '输入 @e3 "a@b.c"'],
      ["click 120,340", "点击 120,340"],
      ["select @e4 \"Pro\"", "选择 @e4 \"Pro\""],
      ["wait \"Done\"", "等待 \"Done\""],
      ["dialog accept", "确认对话框"],
      ["release page-3", "交给你 page-3"],
      ["login github.com", "请求登录 github.com"],
      ["reload", "刷新"],
      ["back", "返回"],
      ["screenshot", "截图"],
      ["点击登录", "点击登录"],
    ]
    for (const [title, action] of cases) {
      const got = browserCategoryAction(row(title))
      assert.equal(got.category, "浏览")
      assert.equal(got.action, action, title)
    }
    setLocale("en")
    assert.equal(browserCategoryAction(row("open example.com")).action, "Open example.com")
  } finally {
    setLocale("zh")
    unreg()
  }
})
