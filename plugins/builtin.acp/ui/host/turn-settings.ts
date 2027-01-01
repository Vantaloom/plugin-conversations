// 模式 / 模型 / 思考强度什么时候算「预选 / 等待切换」（纯函数，单测在 turn-settings.test.ts）。
//
// 一轮开始（或步间取走用户插话并热切成功）时，宿主把当前生效的三项写回会话记录（activeModeId / activeModelId / activeEffort）：
//   · 模型与权限模式：只在会话正在跑、且选的和本轮不同的时候标为预选；
//   · 思考强度（L92）：只要会话已有生效轮次基线（hasActiveBaseline）或正在运行，切换后就一直处于「选中等待切换」状态，
//     直到 ① 下一条用户消息、② 用户插话被取走切换、或 ③ 空闲后被唤醒开轮才真正生效并消除等待态；切回原档位立即消除。

export interface TurnSettings {
  modelId: string
  modeId: string
  effort: string
}

export interface PendingTurnSettings {
  model: boolean
  permissionMode: boolean
  effort: boolean
}

export interface PendingTurnOptions {
  /** 会话是否已有运行过的轮次基线（尚未跑过首轮的新草稿会话为 false，选档即首轮初始档位）。 */
  hasActiveBaseline?: boolean
  /** 当前模型的默认思考档位（当档位列表不含 "default" 项且 activeEffort 为空时，等效已生效档位就是它）。 */
  defaultEffortLevel?: string
  /** 当前模型的档位列表是否包含 "default" 项（缺省 true）。 */
  hasDefaultOption?: boolean
}

/** 思考强度发给宿主前的样子：空和「default」都是不指定。 */
export function normalizeTurnEffort(raw: string | undefined): string {
  const clean = (raw ?? "").trim().toLowerCase()
  return clean === "default" ? "" : clean
}

export function turnSettingsOf(record: { activeModelId?: string; activeModeId?: string; activeEffort?: string }): TurnSettings {
  return {
    modelId: (record.activeModelId ?? "").trim(),
    modeId: (record.activeModeId ?? "").trim(),
    effort: normalizeTurnEffort(record.activeEffort),
  }
}

export function sameTurnSettings(a: TurnSettings, b: TurnSettings): boolean {
  return a.modelId === b.modelId && a.modeId === b.modeId && a.effort === b.effort
}

/** An unmarked automatic draft may have been written by the old mount effect. */
export function selectedModeForNextTurn(
  draftMode: string | undefined,
  userPicked: boolean | undefined,
  appliedMode: string | undefined,
  effectiveMode: string | undefined
): string {
  if (userPicked || (draftMode && draftMode !== "auto")) return effectiveMode ?? ""
  return appliedMode || effectiveMode || ""
}

export function effectiveAppliedTurnEffort(appliedEffort: string, options?: PendingTurnOptions): string {
  const norm = normalizeTurnEffort(appliedEffort)
  if (norm !== "") return norm
  if (options?.hasDefaultOption === false && options.defaultEffortLevel) {
    return normalizeTurnEffort(options.defaultEffortLevel)
  }
  return ""
}

/** 哪几项处于等待切换状态；没有任一项等待切换时返回 undefined。 */
export function pendingTurnSettings(
  running: boolean,
  selected: TurnSettings,
  applied: TurnSettings,
  options?: PendingTurnOptions
): PendingTurnSettings | undefined {
  const effortTrackable = running || Boolean(options?.hasActiveBaseline)
  if (!running && !effortTrackable) return undefined
  const appliedEffort = effectiveAppliedTurnEffort(applied.effort, options)
  const pending = {
    model: running && selected.modelId !== "" && selected.modelId !== applied.modelId,
    permissionMode: running && selected.modeId !== "" && selected.modeId !== applied.modeId,
    effort: effortTrackable && selected.effort !== appliedEffort,
  }
  return pending.model || pending.permissionMode || pending.effort ? pending : undefined
}
