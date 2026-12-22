/**
 * 严格匹配当前显式选中的模型项（绝不回退到 `models[0]` 或第一个未禁用模型）：
 * 未选模型、空串、或所选模型已被禁用/移除时一律返回 `undefined`（界面显示「未选择」并拦截发送）。
 */
export function resolveSelectedComposerModel<T extends { id: string; disabled?: boolean }>(
  models: readonly T[],
  currentModelId: string | undefined
): T | undefined {
  if (!currentModelId) return undefined
  return models.find((model) => model.id === currentModelId && !model.disabled)
}

export function evaluateComposerSubmitGate(params: {
  hasPromptOrAttachments: boolean
  disabled: boolean
  uploadsBlocking: boolean
  hideComposerOptions: boolean
  hasSelectedModel: boolean
  allowWithoutModel: boolean
}): {
  modelMissing: boolean
  canSubmit: boolean
} {
  const modelMissing = !params.hideComposerOptions && !params.hasSelectedModel
  const canSubmit =
    params.hasPromptOrAttachments &&
    !params.disabled &&
    !params.uploadsBlocking &&
    (!modelMissing || params.allowWithoutModel)
  return { modelMissing, canSubmit }
}
