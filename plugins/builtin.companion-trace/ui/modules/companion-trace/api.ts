// 「轨迹」插件对外的公开面：画详情的积木与数据小工具。登记自己的调用样子（外部 agent / ACP 插件）时用它们，
// 长得才和内置的一样。扩展点（贡献列表 TRACE_KINDS、插槽）在 extension-points.ts。

export {
  CopyButton,
  TraceCodeBlock,
  TraceDetailSection,
  TraceDiffBlock,
  TraceEmpty,
  TraceFileList,
  TraceKeyValues,
} from "../../detail-parts"
export { TraceGenericDetail } from "../../builtin-kinds"
export { firstLine, formatDuration, traceStatus, type TraceStatus } from "../../model"
