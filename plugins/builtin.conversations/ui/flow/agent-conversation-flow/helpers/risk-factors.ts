import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../../i18n"

/** 自动审批的理由里，这两句只说「有风险」，是什么风险另外记在 riskFactors 里。 */
const MECHANICAL = "命令含风险因素"
const SEMANTIC = "语义护栏判定存在风险"

const isSemantic = (factor: string) => factor.startsWith("semantic_")

/** 因素的名字，用顿号连起来。自动审批新加的、还没有名字的，写「其他风险」，不露代号。 */
export function riskFactorNames(factors: readonly string[]): string {
  const names = factors.map((factor) => {
    const key = `factor.${factor}`
    const name = t(NS, key)
    return name === key ? t(NS, "factor.other") : name
  })
  return [...new Set(names)].join(t(NS, "factor.separator"))
}

/** 审批卡上的理由，写明具体是哪些风险因素。理由里自己说清了的（参数读不出来、删到了哪里）不动。 */
export function reasonWithFactors(reason: string, factors: readonly string[] = []): string {
  const mechanical = factors.filter((factor) => !isSemantic(factor))
  const semantic = factors.filter(isSemantic)
  let out = reason
  if (mechanical.length > 0) out = out.replace(MECHANICAL, () => t(NS, "factor.mechanical", { names: riskFactorNames(mechanical) }))
  if (semantic.length > 0) out = out.replace(SEMANTIC, () => t(NS, "factor.semantic", { names: riskFactorNames(semantic) }))
  return out
}

/** 审批经过里的理由：只留下因素的名字，去掉「命令含风险因素」这几个字和语义护栏那一句（JEV 另有一段）。 */
export function withoutRiskPhrases(reason: string, factors: readonly string[] = []): string {
  const mechanical = factors.filter((factor) => !isSemantic(factor))
  const out = reason.replace(new RegExp(`；?${SEMANTIC}`), "").replace(/^；/, "")
  return mechanical.length > 0 ? out.replace(MECHANICAL, () => riskFactorNames(mechanical)) : out
}
