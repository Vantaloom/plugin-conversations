import type { Context } from "@vantaloom/workbench-kernel"

import { type ComposerOptionEntry, CONVERSATION_LISTS } from "../modules/conversation/extension-points"
import { MODEL_GATEWAY_SERVICE, type ModelGatewayFrontendService } from "@vantaloom/plugin-sdk/plugins/model-gateway/api"

/** 输入框能选的模型：已启用渠道的可用模型，用户在「配置可用模型」里勾过就只有勾上的；没有渠道时是手写的路由。 */
export function composerModels(
  gateway: Pick<ModelGatewayFrontendService, "usableChannelModels" | "composerVisibleGatewayIds" | "routes">
): ComposerOptionEntry[] {
  const models = gateway.usableChannelModels()
  if (models.length > 0) {
    const chosen = gateway.composerVisibleGatewayIds()
    return models.flatMap((model, index) =>
      model.composerVisible && (!chosen || chosen.has(model.qualifiedId))
        ? [
            {
              id: model.qualifiedId,
              label: model.displayName || model.modelId,
              description: model.channelName,
              order: 10 + index * 10,
            },
          ]
        : []
    )
  }
  return gateway.routes().flatMap((route, index) => {
    const id = route.routeId || route.modelPattern
    if (!route.enabled || route.routeId.startsWith("ch:") || !id) return []
    return [{ id, label: route.displayName || route.modelPattern || id, order: 10 + index * 10 }]
  })
}

/** 模型网关在的时候才有，停用或卸载后菜单里的模型跟着消失。 */
export const composerModelsPlugin = {
  name: "composer-models",
  inject: [MODEL_GATEWAY_SERVICE, "ui"],
  apply(ctx: Context) {
    let disposers: Array<() => void> = []
    const clear = () => {
      for (const dispose of disposers) dispose()
      disposers = []
    }
    const sync = () => {
      clear()
      disposers = composerModels(ctx.modelGateway).map((entry) =>
        ctx.ui.contribute<ComposerOptionEntry>(CONVERSATION_LISTS.models, entry)
      )
    }
    sync()
    const unsubscribe = ctx.modelGateway.subscribe(sync)
    ctx.effect(
      () => () => {
        unsubscribe()
        clear()
      },
      "conversationData.composerModels"
    )
  },
}
