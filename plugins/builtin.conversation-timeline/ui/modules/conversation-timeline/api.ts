// 轮次时间轴（builtin.conversation-timeline）对外的公开面。

/**
 * 请时间轴把某个会话滚到某一轮（和点时间轴那一下同一个跳法）：会话开着就马上滚，刚请壳子导航过去的等它的时间轴挂上来
 * 再滚（最多等 ROUND_JUMP_WAIT_MS）。先请求再导航。
 */
export { requestRoundJump, ROUND_JUMP_WAIT_MS } from "../../round-jump-requests"
