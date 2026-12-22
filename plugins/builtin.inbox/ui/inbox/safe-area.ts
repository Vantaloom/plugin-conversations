// 安全区：点开收件箱后，指针从入口按钮斜着移向面板时会经过「会话」列表上方的一片三角区（离开按钮的那一点 →
// 面板左上角 → 面板左下角），在这里面面板不收。纯几何，单测在 safe-area.test.ts。

export interface Point {
  x: number
  y: number
}

export interface Rect {
  left: number
  top: number
  right: number
  bottom: number
}

/** 离开点与面板左边沿两端围成的三角；离开点往回让一点，让刚出按钮边缘的那一下也算在里面。 */
export function safeTriangle(exit: Point, panel: Rect, slack = 6): [Point, Point, Point] {
  const towardsPanel = exit.x < panel.left ? -slack : slack
  return [
    { x: exit.x + towardsPanel, y: exit.y },
    { x: panel.left, y: panel.top },
    { x: panel.left, y: panel.bottom },
  ]
}

function cross(o: Point, a: Point, b: Point): number {
  return (a.x - o.x) * (b.y - o.y) - (a.y - o.y) * (b.x - o.x)
}

/** 点在三角形里（含边上）。 */
export function pointInTriangle(p: Point, [a, b, c]: readonly [Point, Point, Point]): boolean {
  const d1 = cross(p, a, b)
  const d2 = cross(p, b, c)
  const d3 = cross(p, c, a)
  const hasNeg = d1 < 0 || d2 < 0 || d3 < 0
  const hasPos = d1 > 0 || d2 > 0 || d3 > 0
  return !(hasNeg && hasPos)
}

export function pointInRect(p: Point, r: Rect): boolean {
  return p.x >= r.left && p.x <= r.right && p.y >= r.top && p.y <= r.bottom
}
