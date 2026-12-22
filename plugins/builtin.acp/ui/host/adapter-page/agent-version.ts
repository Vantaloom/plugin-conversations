// L42：智能体程序的版本与测过的范围比较（与 adapterkit.CompareVersions 同一规则：x.y.z 逐段比，预发布排在正式版前）。

const VERSION_RE = /\d+\.\d+\.\d+(?:-[0-9A-Za-z][0-9A-Za-z.-]*)?/

function splitVersion(v: string): { core: [number, number, number]; pre: string } {
  const m = VERSION_RE.exec(v)?.[0] ?? ""
  const dash = m.indexOf("-")
  const core = dash >= 0 ? m.slice(0, dash) : m
  const pre = dash >= 0 ? m.slice(dash + 1) : ""
  const parts = core.split(".").map((p) => Number.parseInt(p, 10) || 0)
  return { core: [parts[0] ?? 0, parts[1] ?? 0, parts[2] ?? 0], pre }
}

/** -1 a < b，0 相等，1 a > b；没有版本号的文字按 0.0.0。 */
export function compareAgentVersions(a: string, b: string): number {
  const va = splitVersion(a)
  const vb = splitVersion(b)
  for (let i = 0; i < 3; i++) {
    const x = va.core[i] ?? 0
    const y = vb.core[i] ?? 0
    if (x !== y) return x < y ? -1 : 1
  }
  if (va.pre === vb.pre) return 0
  if (!va.pre) return 1
  if (!vb.pre) return -1
  return va.pre < vb.pre ? -1 : 1
}

export type AgentVersionStanding = "unknown" | "too_old" | "untested_newer" | "ok"

/** 当前版本相对测过范围的位置：低于最低（启动会被拒）、高于测过的最高（只提示）。 */
export function agentVersionStanding(
  installed: string | undefined,
  minVersion: string | undefined,
  maxTestedVersion: string | undefined
): AgentVersionStanding {
  if (!installed) return "unknown"
  if (minVersion && compareAgentVersions(installed, minVersion) < 0) return "too_old"
  if (maxTestedVersion && compareAgentVersions(installed, maxTestedVersion) > 0) return "untested_newer"
  return "ok"
}
