// 从路由里认出当前显式选中的会话：
//   · /conversations/<id>、/projects/<p>/c/<id>、/reviews/<号>/c/<审查会话> 返回对应的真实会话 ID；
//   · 尚未选中任何会话的初始页（/factory/overview、/、/conversations）返回 null，主画布展示「未选中对话」占位面板。

export function isConversationOverviewRoute(route: string): boolean {
  return (
    route === "/factory/overview" ||
    route === "/" ||
    route === "/conversations" ||
    route === "/conversations/"
  )
}

export function conversationIdFromRoute(route: string, _homeConversationId?: string): string | null {
  if (isConversationOverviewRoute(route)) {
    return null
  }
  const direct = /^\/conversations\/([^/]+)/.exec(route)
  if (direct) {
    const id = decodeURIComponent(direct[1]!)
    return id || null
  }
  const inProject = /^\/projects\/[^/]+\/c\/([^/]+)/.exec(route)
  if (inProject) {
    const id = decodeURIComponent(inProject[1]!)
    return id || null
  }
  const inReview = /^\/reviews\/[^/]+\/c\/([^/]+)/.exec(route)
  if (inReview) {
    const id = decodeURIComponent(inReview[1]!)
    return id || null
  }
  return null
}
