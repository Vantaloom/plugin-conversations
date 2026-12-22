// 审批设置的读写：存在 harness 策略里（倒计时、到点怎么办、命令白名单），由后端执行——harness 拦下的工具调用
// 和外部智能体的权限请求都按它办。写的时候带上读到的版本号，整份策略回写（只改 approval 这一块）。

import { create } from "@bufbuild/protobuf"
import {
  ApprovalSettingsSchema,
  ApprovalTimeoutAction,
  CommandMetaSchema,
  GetHarnessPolicyRequestSchema,
  HarnessPolicySchema,
  HarnessService,
  NodeTargetSchema,
  QosTier,
  UpdateHarnessPolicyRequestSchema,
  type HarnessPolicy,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

export type ApprovalTimeoutMode = "wait" | "approve" | "reject"

export interface ApprovalSettingsView {
  timeoutSeconds: number
  timeoutMode: ApprovalTimeoutMode
  allowlist: string[]
}

interface Loaded {
  policy: HarnessPolicy
  revision: bigint
}

function modeOf(action: ApprovalTimeoutAction): ApprovalTimeoutMode {
  if (action === ApprovalTimeoutAction.APPROVE) return "approve"
  if (action === ApprovalTimeoutAction.REJECT) return "reject"
  return "wait"
}

function actionOf(mode: ApprovalTimeoutMode): ApprovalTimeoutAction {
  if (mode === "approve") return ApprovalTimeoutAction.APPROVE
  if (mode === "reject") return ApprovalTimeoutAction.REJECT
  return ApprovalTimeoutAction.WAIT
}

export class ApprovalSettingsClient {
  private readonly ctx: Context
  private loaded: Loaded | null = null

  constructor(ctx: Context) {
    this.ctx = ctx
  }

  private rpc() {
    return this.ctx.backend.transport.client(HarnessService)
  }

  private targetNodeId(): string {
    return this.ctx.backend?.nodeId || "local"
  }

  async load(): Promise<ApprovalSettingsView> {
    const res = await this.rpc().getHarnessPolicy(
      create(GetHarnessPolicyRequestSchema, {
        target: create(NodeTargetSchema, { nodeId: this.targetNodeId() }),
      })
    )
    const policy = res.policy ?? create(HarnessPolicySchema, {})
    this.loaded = { policy, revision: res.resource?.revision ?? 0n }
    const a = policy.approval
    return {
      timeoutSeconds: a?.timeoutSeconds ?? 0,
      timeoutMode: modeOf(a?.timeoutAction ?? ApprovalTimeoutAction.WAIT),
      allowlist: [...(a?.commandAllowlist ?? [])],
    }
  }

  async save(next: ApprovalSettingsView): Promise<ApprovalSettingsView> {
    if (!this.loaded) await this.load()
    const { policy, revision } = this.loaded!
    const updated = create(HarnessPolicySchema, {
      ...policy,
      approval: create(ApprovalSettingsSchema, {
        timeoutSeconds: Math.max(0, Math.floor(next.timeoutSeconds)),
        timeoutAction: actionOf(next.timeoutMode),
        commandAllowlist: next.allowlist,
      }),
    })
    const res = await this.rpc().updateHarnessPolicy(
      create(UpdateHarnessPolicyRequestSchema, {
        meta: create(CommandMetaSchema, {
          commandId: typeof crypto !== "undefined" && typeof crypto.randomUUID === "function" ? crypto.randomUUID() : `ap-${Date.now()}`,
          expectedRevision: revision,
          targetNodeId: this.targetNodeId(),
          qos: QosTier.P1_CONTROL,
          clientSentAtUnixMs: BigInt(Date.now()),
        }),
        policy: updated,
      })
    )
    this.loaded = { policy: res.policy ?? updated, revision: res.resource?.revision ?? revision }
    const a = this.loaded.policy.approval
    return {
      timeoutSeconds: a?.timeoutSeconds ?? 0,
      timeoutMode: modeOf(a?.timeoutAction ?? ApprovalTimeoutAction.WAIT),
      allowlist: [...(a?.commandAllowlist ?? [])],
    }
  }
}
