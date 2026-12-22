import assert from "node:assert/strict"
import test from "node:test"

import {
  addReadIds,
  badgeText,
  conversationOfRoute,
  isItemMuted,
  itemsShownIn,
  MAX_READ_IDS,
  orderItems,
  pruneMuted,
  pruneReadIds,
  relativeAge,
  unreadCount,
} from "./read-state"
import { pointInRect, pointInTriangle, safeTriangle } from "./safe-area"

const Icon = () => null
const item = (id: string, conversationId: string, createdAt?: number, shownIn?: string[]) => ({
  id,
  conversationId,
  icon: Icon,
  status: "等待审批",
  summary: id,
  createdAt,
  shownIn,
})

test("read ids: added once, capped, pruned to the live items", () => {
  const a = addReadIds([], ["x", "y", "x"])
  assert.deepEqual(a, ["x", "y"])
  assert.equal(addReadIds(a, ["y"]), a, "no change keeps the same array")
  const many = addReadIds([], Array.from({ length: MAX_READ_IDS + 5 }, (_, i) => `id-${i}`))
  assert.equal(many.length, MAX_READ_IDS)
  assert.equal(many[0], "id-5", "the oldest are dropped first")
  assert.deepEqual(pruneReadIds(["x", "y", "z"], new Set(["y"])), ["y"])
  const same = ["y"]
  assert.equal(pruneReadIds(same, new Set(["y", "q"])), same)
})

test("mute covers the conversation and its sub-agent conversations; badge counts unread and unmuted", () => {
  const parentOf = new Map<string, string | undefined>([
    ["root", undefined],
    ["child", "root"],
    ["grandchild", "child"],
    ["other", undefined],
  ])
  const muted = new Set(["root"])
  assert.equal(isItemMuted(item("1", "grandchild"), muted, parentOf), true)
  assert.equal(isItemMuted(item("2", "other"), muted, parentOf), false)
  const items = [item("1", "grandchild"), item("2", "other"), item("3", "other")]
  assert.equal(unreadCount(items, new Set(["3"]), muted, parentOf), 1)
  assert.deepEqual(pruneMuted(["root", "gone"], new Set(["root"])), ["root"])
  assert.equal(badgeText(7), "7")
  assert.equal(badgeText(120), "99+")
})

test("newest first; shown in the open conversation or any ancestor listed", () => {
  const ordered = orderItems([item("a", "c", 1), item("b", "c", 3), item("c", "c", 2)])
  assert.deepEqual(ordered.map((i) => i.id), ["b", "c", "a"])
  const items = [item("a", "child", 1, ["child", "root"]), item("b", "x", 1)]
  assert.deepEqual(itemsShownIn(items, "root"), ["a"])
  assert.deepEqual(itemsShownIn(items, "x"), ["b"])
  assert.deepEqual(itemsShownIn(items, null), [])
  assert.equal(conversationOfRoute("/conversations/abc%20d"), "abc d")
  assert.equal(conversationOfRoute("/conversations/abc/more"), "abc")
  assert.equal(conversationOfRoute("/terminals/x"), null)
  assert.deepEqual(relativeAge(undefined, 1000), { key: "justNow", n: 0 })
  assert.deepEqual(relativeAge(0 + 1, 1 + 5 * 60_000), { key: "minutes", n: 5 })
  assert.deepEqual(relativeAge(1, 1 + 3 * 3_600_000), { key: "hours", n: 3 })
})

test("safe triangle: towards the panel counts, sideways off it does not", () => {
  const panel = { left: 300, top: 0, right: 660, bottom: 800 }
  const tri = safeTriangle({ x: 120, y: 18 }, panel)
  assert.equal(pointInTriangle({ x: 200, y: 60 }, tri), true, "diagonal towards the panel")
  assert.equal(pointInTriangle({ x: 290, y: 700 }, tri), true, "near the panel's lower edge")
  assert.equal(pointInTriangle({ x: 140, y: 400 }, tri), false, "straight down the list")
  assert.equal(pointInTriangle({ x: 60, y: 18 }, tri), false, "back to the left")
  assert.equal(pointInRect({ x: 301, y: 5 }, panel), true)
  assert.equal(pointInRect({ x: 299, y: 5 }, panel), false)
})
