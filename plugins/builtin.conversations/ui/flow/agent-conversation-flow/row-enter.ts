// 哪些行该放进场动画（#99）。纯函数。
//
// 行的进场动画（agent-flow-in：淡入 + 上移 6px）只给**真的新来的**行：对话流挂上
// 之后才追加到末尾的事件。其余挂载——切换会话整份重挂、滚动时虚拟窗口新收进来的
// 行、量完高度后多露出来的行、往上补的更早一页——都是「本来就在那儿」的内容，
// 放一遍淡入只会让页面在停定之后还在闪。
//
// 判据：出现在「上一次已知的最后一行」之后的新 key = 新来的；夹在中间或排在前面
// 的新 key（补更早的页、折叠分组重算出的新 key）不算。上一次已知的行一行都不在了
// （整份换掉）算重置：全部静止。

export type RowEnterState = {
  known: ReadonlySet<string>
  fresh: ReadonlySet<string>
}

export function initialRowEnter(keys: readonly string[]): RowEnterState {
  return { known: new Set(keys), fresh: new Set() }
}

export function nextRowEnter(
  previous: RowEnterState,
  keys: readonly string[]
): RowEnterState {
  let lastKnown = -1
  let unknown = 0
  for (let index = 0; index < keys.length; index += 1) {
    if (previous.known.has(keys[index]!)) lastKnown = index
    else unknown += 1
  }
  if (unknown === 0) return previous
  const known = new Set(previous.known)
  for (const key of keys) known.add(key)
  // 以前有行、现在一行都对不上 = 整份换掉（回退 / 重新拉取）：不算新来的。
  if (lastKnown === -1 && previous.known.size > 0) {
    return { known, fresh: new Set() }
  }
  const fresh = new Set<string>()
  for (let index = lastKnown + 1; index < keys.length; index += 1) {
    const key = keys[index]!
    if (!previous.known.has(key)) fresh.add(key)
  }
  return { known, fresh }
}
