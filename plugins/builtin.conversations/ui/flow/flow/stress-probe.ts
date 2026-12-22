/**
 * 压测对照（地址栏带 `?stress=…` 才有）：开着时记录行高预测的次数与耗时，挂到 window.__vtlFlowProbe 给
 * scripts/ui-audit/stress.mjs 读；`&nopredict=1` 不算行高、退回估值，对照算高的开销与效果。
 */
const params = typeof window === "undefined" ? null : new URLSearchParams(window.location.search)

export const STRESS_PROBE = params?.has("stress") ? { nopredict: params.get("nopredict") === "1" } : null
