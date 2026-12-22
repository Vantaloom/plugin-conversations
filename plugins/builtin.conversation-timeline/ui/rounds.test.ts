import assert from "node:assert/strict"
import test from "node:test"

import { buildRounds, followOffset, gravity, stepToward, tickLengths } from "./rounds"

type Ev = Parameters<typeof buildRounds>[0][number]
const ev = (id: string, kind: string, title = "", detail?: string): Ev => ({ id, kind, title, detail }) as Ev

test("按用户消息切轮；第一条用户消息之前的不算；内容量 = 这一轮所有事件的字数", () => {
  const rounds = buildRounds([
    ev("sys", "system-note", "开场"),
    ev("u1", "user", "你好"),
    ev("a1", "assistant", "嗯", "细节"),
    ev("t1", "tool", "ls", "a\nb"),
    ev("u2", "user", "再来"),
  ])
  assert.deepEqual(rounds.map((r) => r.id), ["u1", "u2"])
  assert.equal(rounds[0]!.volume, 2 + 1 + 2 + 2 + 3)
  assert.equal(rounds[1]!.volume, 2)
})

test("横线长度按内容量的对数摊开：最少的最短、最多的最长；都一样时取中间", () => {
  const rounds = [10, 100, 100_000].map((volume, i) => ({ id: `u${i}`, user: ev(`u${i}`, "user"), volume }))
  const lengths = tickLengths(rounds, 6, 18)
  assert.equal(lengths[0], 6)
  assert.equal(lengths[2], 18)
  assert.ok(lengths[1]! > 6 && lengths[1]! < 12, "对数：100 字比 10 字长一点，远不到十万字那么长")
  assert.deepEqual(tickLengths(rounds.map((r) => ({ ...r, volume: 5 })), 6, 18), [12, 12, 12])
  assert.deepEqual(tickLengths([], 6, 18), [])
})

test("引力：指针正下方最大，越远越小", () => {
  assert.equal(gravity(0, 20), 1)
  assert.ok(gravity(10, 20) > gravity(30, 20))
  assert.ok(gravity(100, 20) < 0.001)
})

test("时间轴自己的滚动：正在读的那根出了不渐隐的那一段才挪、只挪够的；两头夹住", () => {
  const base = { view: 200, content: 2000, fade: 30 }
  assert.equal(followOffset({ ...base, y: 100, offset: 0 }), 0)
  assert.equal(followOffset({ ...base, y: 190, offset: 0 }), 20)
  assert.equal(followOffset({ ...base, y: 500, offset: 600 }), 470)
  assert.equal(followOffset({ ...base, y: 1990, offset: 0 }), 1800)
  assert.equal(followOffset({ ...base, y: 5, offset: 300 }), 0)
  assert.equal(followOffset({ ...base, content: 150, y: 140, offset: 0 }), 0)
})

test("高亮一根一根地走：近的每帧一根，远的先跳到只差几根的地方", () => {
  assert.equal(stepToward(3, 3, 8), 3)
  assert.equal(stepToward(3, 5, 8), 4)
  assert.equal(stepToward(5, 3, 8), 4)
  assert.equal(stepToward(0, 100, 8), 92)
  assert.equal(stepToward(100, 0, 8), 8)
  assert.equal(stepToward(-1, 7, 8), 7)
  const walk = (from: number, to: number) => {
    const seen: number[] = []
    for (let shown = from; shown !== to; ) {
      shown = stepToward(shown, to, 8)
      seen.push(shown)
    }
    return seen
  }
  assert.deepEqual(walk(10, 17), [11, 12, 13, 14, 15, 16, 17])
  assert.deepEqual(walk(10, 30), [22, 23, 24, 25, 26, 27, 28, 29, 30])
})
