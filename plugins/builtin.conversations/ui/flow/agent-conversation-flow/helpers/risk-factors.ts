import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../../i18n"

/** 自动审批的理由里，这两句只说「有风险」，是什么风险另外记在 riskFactors 里。 */
const MECHANICAL = "命令含风险因素"
const SEMANTIC = "语义护栏判定存在风险"

const isSemantic = (factor: string) => factor.startsWith("semantic_")

/** 因素的名字；自动审批新加的、还没有名字的，原样写。 */
function names(factors: readonly string[]): string {
  const list = [...new Set(factors)].map((factor) => {
    const key = `factor.${factor}`
    const name = t(NS, key)
    return name === key ? factor : name
  })
  return list.join(t(NS, "factor.separator"))
}

/** 自动审批的理由，写明具体是哪些风险因素。理由里自己说清了的（参数读不出来、删到了哪里）不动。 */
export function reasonWithFactors(reason: string, factors: readonly string[] = []): string {
  const mechanical = factors.filter((factor) => !isSemantic(factor))
  const semantic = factors.filter(isSemantic)
  let out = reason
  if (mechanical.length > 0) out = out.replace(MECHANICAL, () => t(NS, "factor.mechanical", { names: names(mechanical) }))
  if (semantic.length > 0) out = out.replace(SEMANTIC, () => t(NS, "factor.semantic", { names: names(semantic) }))
  return out
}
