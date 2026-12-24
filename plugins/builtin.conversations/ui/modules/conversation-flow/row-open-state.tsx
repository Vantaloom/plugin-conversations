import * as React from "react"

// ── 折叠行的展开态：从行里提出来，交给 AgentConversationFlow 统一保管 ──────
//
// 旧写法是每一行自己一个 useState，而这条流是**虚拟列表**：行滚出
// OVERSCAN_EXIT 就被卸载；宿主换布局（点文件名开一张侧边卡片/标签）还会把整棵
// 对话子树重挂。两种情况都把 useState 打回默认值——用户展开的一切一声不响地
// 全收了回去，而父层还留着那一行**展开时**的高度（measuredHeights 从不回收），
// 于是回来的行占着一个高格子却渲染成收起态，把下面的内容全顶歪。
//
// 展开态是**用户的选择**，寿命必须长过渲染这一行的那个组件实例。所以：
//
//  - 活的真源是一张 rowId → 用户选择的 Map，由容器持有；
//  - 再按 scrollRestoreKey 分桶写进模块级 OPEN_MEMORY（与 SCROLL_MEMORY 同一
//    套分桶口径与容量策略），于是整棵子树重挂之后原样恢复。会话级数据，
//    页面刷新即弃。
//
// 订阅按 rowId 分：一次展开只重渲染那一行，不惊动同屏的其它行。store 本身
// 身份恒定，Context 消费者不会因为某一行开合而集体重渲染。
//
// 另一半价值在容器侧：`write` 是唯一的展开信号入口，容器借它抓「展开锚」
// （见 agent-conversation-flow.tsx 的 EXPAND_ANCHOR_HOLD_MS 一节）。在这之前
// 列表只能从高度快照去**猜**用户是不是展开了，而它猜错过两次。

/** 展开记忆的分桶上限（一个会话一条，与 SCROLL_MEMORY 同量级）。 */
const OPEN_MEMORY_LIMIT = 64

/** 单个分桶最多记多少行的选择——极长会话里也不至于无界增长。 */
const OPEN_MEMORY_ROWS_LIMIT = 4096

const OPEN_MEMORY = new Map<string, Map<string, boolean>>()

type RowOpenListener = () => void

type FlowRowOpenStore = {
  /** 读一行的展开态；用户没有选过时回退到调用方给的默认值。 */
  read(rowId: string, defaultOpen: boolean): boolean
  /** 写入用户选择：唤醒这一行 + 通知容器抓锚。 */
  write(rowId: string, next: boolean): void
  subscribe(rowId: string, listener: RowOpenListener): () => void
  /**
   * 换分桶（换会话）。**必须在子行渲染之前调用**——布局副作用是子先父后，
   * 等到父的副作用才换桶，行已经按默认值量过一次高度了（回来的那一帧会闪）。
   * 因此它只做静默替换，广播留给 flushRebind 在副作用里补。同键重复调用无效。
   */
  rebind(memoryKey: string | undefined, saved?: ReadonlyMap<string, boolean>): void
  /** 把 rebind 欠下的那次广播补掉（在布局副作用里调用）。 */
  flushRebind(): void
  /** 展开/收起发生时的回调（容器用它抓展开锚）。传 undefined 解绑。 */
  setToggleHandler(
    handler: ((rowId: string, next: boolean) => void) | undefined
  ): void
}

function createFlowRowOpenStore(): FlowRowOpenStore {
  let memoryKey: string | undefined
  let bound = false
  let values = new Map<string, boolean>()
  let pendingBroadcast = false
  let toggleHandler: ((rowId: string, next: boolean) => void) | undefined
  const listeners = new Map<string, Set<RowOpenListener>>()

  function emit(rowId: string) {
    const bucket = listeners.get(rowId)
    if (!bucket) {
      return
    }
    // 复制一份再遍历：监听器在回调里退订是常态（行正好卸载）。
    for (const listener of [...bucket]) {
      listener()
    }
  }

  function emitAll() {
    for (const bucket of [...listeners.values()]) {
      for (const listener of [...bucket]) {
        listener()
      }
    }
  }

  return {
    read(rowId, defaultOpen) {
      const stored = values.get(rowId)
      return stored === undefined ? defaultOpen : stored
    },
    write(rowId, next) {
      values.set(rowId, next)
      if (values.size > OPEN_MEMORY_ROWS_LIMIT) {
        // Map 按插入序，超额从最早的一条开始丢。
        const oldest = values.keys().next().value
        if (oldest !== undefined && oldest !== rowId) {
          values.delete(oldest)
        }
      }
      // 先给容器抓锚（它要读的是**这一帧还没变**的行偏移），再唤醒行。
      toggleHandler?.(rowId, next)
      emit(rowId)
    },
    subscribe(rowId, listener) {
      let bucket = listeners.get(rowId)
      if (!bucket) {
        bucket = new Set()
        listeners.set(rowId, bucket)
      }
      const own = bucket
      own.add(listener)
      return () => {
        own.delete(listener)
        if (own.size === 0 && listeners.get(rowId) === own) {
          listeners.delete(rowId)
        }
      }
    },
    rebind(nextKey, saved) {
      if (bound && nextKey === memoryKey && !saved) {
        return
      }
      bound = true
      memoryKey = nextKey
      if (!nextKey) {
        // 宿主没给记忆键（预览/未接线场景）：只在组件活着期间记，不进模块表，
        // 免得两个毫无关系的会话共用一个匿名桶。
        values = new Map()
        pendingBroadcast = true
        return
      }
      const bucket = saved ? new Map(saved) : OPEN_MEMORY.get(nextKey) ?? new Map<string, boolean>()
      // delete + set 把桶挪到插入序末尾 = 一次 LRU 触碰。
      OPEN_MEMORY.delete(nextKey)
      OPEN_MEMORY.set(nextKey, bucket)
      while (OPEN_MEMORY.size > OPEN_MEMORY_LIMIT) {
        const oldest = OPEN_MEMORY.keys().next().value
        if (oldest === undefined || oldest === nextKey) {
          break
        }
        OPEN_MEMORY.delete(oldest)
      }
      // 直接把桶当活表用 = 写穿：用户每点一次就已经存下了，不依赖卸载时机
      // （宿主随时可能把整个 pane 拆掉）。
      values = bucket
      pendingBroadcast = true
    },
    flushRebind() {
      if (!pendingBroadcast) {
        return
      }
      pendingBroadcast = false
      emitAll()
    },
    setToggleHandler(handler) {
      toggleHandler = handler
    },
  }
}

// 没有 Provider 时的兜底 store。理论上不会用到（行只在 AgentConversationFlow
// 里渲染），给一个真 store 而不是 null，是为了万一被单独渲染时展开仍点得动。
const DETACHED_ROW_OPEN_STORE = createFlowRowOpenStore()

const FlowRowOpenContext = React.createContext<FlowRowOpenStore>(
  DETACHED_ROW_OPEN_STORE
)

/**
 * 一行的展开态。
 *
 * `rowId` 必须**稳定且唯一**：一律从事件 id 派生，一行有多个互不相干的开关时
 * 加显式后缀（`${event.id}:raw`、`${event.id}:files`）。
 *
 * `defaultOpen` 是**用户没有选过时**的取值，每次渲染都重新读——所以像
 * 「跟着 autoOpen 走」「流式期间自动展开」这类由 props 推导的默认值不需要再写
 * 同步 effect：默认值一变，没被用户碰过的行自然跟着变；被用户碰过的行则守住
 * 自己的选择（这正是旧的 `useEffect(() => setOpen(autoOpen))` 做不到的一半）。
 */
function useRowOpen(
  rowId: string,
  defaultOpen = false
): [boolean, (next: boolean) => void] {
  const store = React.useContext(FlowRowOpenContext)
  // 事件没有 id 时不能拿空串当键——那会让所有这类行共用一条状态，展开一条
  // 全都展开。这种行退回组件本地 state：它本来就没有稳定身份，也就谈不上
  // 跨挂载记忆（getEventRowKey 为此留的 `index-N` 退路同理只是个占位）。
  const keyed = rowId.length > 0
  const [localOpen, setLocalOpen] = React.useState(defaultOpen)
  const subscribe = React.useCallback(
    (listener: RowOpenListener) =>
      keyed ? store.subscribe(rowId, listener) : () => {},
    [store, rowId, keyed]
  )
  const getSnapshot = React.useCallback(
    () => (keyed ? store.read(rowId, defaultOpen) : defaultOpen),
    [store, rowId, keyed, defaultOpen]
  )
  const stored = React.useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
  const setOpen = React.useCallback(
    (next: boolean) => {
      if (keyed) {
        store.write(rowId, next)
        return
      }
      setLocalOpen(next)
    },
    [store, rowId, keyed]
  )
  return [keyed ? stored : localOpen, setOpen]
}

export {
  FlowRowOpenContext,
  createFlowRowOpenStore,
  useRowOpen,
  type FlowRowOpenStore,
}
