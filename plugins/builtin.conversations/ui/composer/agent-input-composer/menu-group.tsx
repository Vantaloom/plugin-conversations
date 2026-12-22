import * as React from "react"

// Composer 菜单互斥组：输入框周围的各个下拉/弹层（模式 / 模型 / 思考强度 / 上下文
// 用量 / 主机 / 文件夹…）共享一个「当前打开的菜单 id」，打开一个会把其它的关掉，
// 保证同一时刻只有一个菜单展开（独占）。用法：把 composer 子树包进
// <ComposerMenuProvider>，每个菜单 root 展开 useComposerMenu() 返回的 open/onOpenChange。
// 没有 provider 时回退为非受控（open/onOpenChange 为 undefined），行为与从前一致。

type ComposerMenuContextValue = {
  openId: string | null
  setOpenId: (id: string | null) => void
}

const ComposerMenuContext =
  React.createContext<ComposerMenuContextValue | null>(null)

export function ComposerMenuProvider({
  children,
}: {
  children: React.ReactNode
}) {
  const [openId, setOpenId] = React.useState<string | null>(null)
  const value = React.useMemo(() => ({ openId, setOpenId }), [openId])
  return (
    <ComposerMenuContext.Provider value={value}>
      {children}
    </ComposerMenuContext.Provider>
  )
}

export function useComposerMenu(): {
  open?: boolean
  onOpenChange?: (open: boolean) => void
} {
  const ctx = React.useContext(ComposerMenuContext)
  const id = React.useId()
  if (!ctx) {
    return {}
  }
  return {
    open: ctx.openId === id,
    onOpenChange: (open: boolean) =>
      ctx.setOpenId(open ? id : ctx.openId === id ? null : ctx.openId),
  }
}
