import { create } from "@bufbuild/protobuf"
import {
  AcpHostService,
  AgentTrackMode,
  CommandMetaSchema,
  DeleteRuntimeOverrideRequestSchema,
  GetRuntimeDirectApiKeyRequestSchema,
  ListRuntimeOverridesRequestSchema,
  NodeTargetSchema,
  OfficialModelOptionSchema,
  QosTier,
  RuntimeOverrideConfigSchema,
  UpsertRuntimeOverrideRequestSchema,
  type OfficialModelOption,
  type RuntimeOverrideConfig,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import type {
  AcpOfficialModel,
  AcpRuntimeOverride,
  AcpTrackMode,
} from "../../modules/acp/api"
import { NS } from "../i18n"

const EMPTY_OVERRIDES: readonly AcpRuntimeOverride[] = Object.freeze([])

export function fromProtoTrackMode(mode: AgentTrackMode): AcpTrackMode | undefined {
  if (mode === AgentTrackMode.OFFICIAL_SUBSCRIPTION) return "official"
  if (mode === AgentTrackMode.DIRECT_ENDPOINT) return "direct"
  if (mode === AgentTrackMode.CUSTOM_GATEWAY) return "custom"
  return undefined
}

export function toProtoTrackMode(mode?: AcpTrackMode): AgentTrackMode {
  if (mode === "official") return AgentTrackMode.OFFICIAL_SUBSCRIPTION
  if (mode === "direct") return AgentTrackMode.DIRECT_ENDPOINT
  if (mode === "custom") return AgentTrackMode.CUSTOM_GATEWAY
  return AgentTrackMode.UNSPECIFIED
}

export function mapOfficialModel(m: OfficialModelOption): AcpOfficialModel {
  return {
    id: m.id,
    label: m.label || m.id,
    description: m.description || undefined,
    isDefault: m.isDefault,
    supportedEfforts:
      m.supportedEfforts.length > 0 ? Object.freeze([...m.supportedEfforts]) : undefined,
    defaultEffort: m.defaultEffort || undefined,
    effortsReported: m.effortsReported || undefined,
  }
}

export function mapOverrideConfig(c: RuntimeOverrideConfig): AcpRuntimeOverride {
  return {
    runtimeId: c.runtimeId,
    displayName: c.displayName || undefined,
    disabled: c.disabled,
    executablePath: c.executablePath || undefined,
    launchAlias: c.launchAlias || undefined,
    defaultTrackMode: fromProtoTrackMode(c.defaultTrackMode),
    allowUnsafeCustomConnection: c.allowUnsafeCustomConnection,
    proxyId: c.proxyId || undefined,
    enabledOfficialModels: [...c.enabledOfficialModels],
    officialModelsFilterInitialized: c.officialModelsFilterInitialized,
    composerVisibleOfficialModels: [...c.composerVisibleOfficialModels],
    composerOfficialFilterInitialized: c.composerOfficialFilterInitialized,
    directBaseUrl: c.directBaseUrl || undefined,
    directHeaders: { ...c.directHeaders },
    directModels: c.directModels.map(mapOfficialModel),
    enabledDirectModels: [...c.enabledDirectModels],
    directModelsFilterInitialized: c.directModelsFilterInitialized,
    composerVisibleDirectModels: [...c.composerVisibleDirectModels],
    composerDirectFilterInitialized: c.composerDirectFilterInitialized,
    preserveNativeToolsInGateway: c.preserveNativeToolsInGateway,
    disableContextSync: c.disableContextSync || undefined,
    baseRuntimeId: c.baseRuntimeId || undefined,
    iconKey: c.iconKey || undefined,
    customIconUrl: c.customIconUrl || undefined,
    extraArgs: [...c.extraArgs],
    extraEnv: { ...c.extraEnv },
    installSource: c.installSource || undefined,
    installChannel: c.installChannel || undefined,
    installVersionPin: c.installVersionPin || undefined,
    installMirrorPrefix: c.installMirrorPrefix || undefined,
    installProxyId: c.installProxyId || undefined,
    sessionStoreDir: c.sessionStoreDir || undefined,
  }
}

/** A patched text field: the patch when given (trimmed, "" clears), else the stored value. */
function pickText(patch: string | undefined, existing: string | undefined): string {
  return patch !== undefined ? patch.trim() : (existing ?? "")
}

export class RuntimeOverridesClient {
  private readonly ctx: Context
  private readonly nodeId: string
  private readonly onChanged: () => void
  private overrideList: readonly AcpRuntimeOverride[] = EMPTY_OVERRIDES
  private readonly rawByRuntime = new Map<string, RuntimeOverrideConfig>()
  private loaded = false
  private loadingPromise: Promise<void> | null = null
  /** L49: the newest list request — an older answer arriving later is dropped. */
  private fetchSeq = 0

  constructor(ctx: Context, onChanged: () => void, nodeId = "local") {
    this.ctx = ctx
    this.onChanged = onChanged
    this.nodeId = nodeId.trim() || "local"
  }

  isLoaded(): boolean {
    return this.loaded
  }

  isLoading(): boolean {
    return this.loadingPromise !== null
  }

  isConnectV1(): boolean {
    const conn = this.ctx.backend.getConnectionSnapshot()
    return conn.connected && conn.wireMode === "connect-v1"
  }

  requireConnectV1(): void {
    if (!this.isConnectV1()) {
      throw new Error(t(NS, "error.disconnected"))
    }
  }

  private rpc() {
    return this.ctx.backend.forNode(this.nodeId).transport.client(AcpHostService)
  }

  private makeCmdMeta() {
    return create(CommandMetaSchema, {
      commandId: `acp-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`,
      targetNodeId: this.nodeId,
      qos: QosTier.P0_INTERACTIVE,
    })
  }

  reset(): void {
    this.loaded = false
    this.loadingPromise = null
    this.overrideList = EMPTY_OVERRIDES
    this.rawByRuntime.clear()
  }

  overrides(): readonly AcpRuntimeOverride[] {
    if (!this.isConnectV1()) return EMPTY_OVERRIDES
    return this.overrideList
  }

  async fetchOverrides(options?: { force?: boolean; throwOnError?: boolean }): Promise<void> {
    if (!this.isConnectV1()) {
      if (options?.throwOnError) {
        this.requireConnectV1()
      }
      return
    }
    if (!options?.force && this.loadingPromise) {
      return this.loadingPromise
    }
    let p: Promise<void> | null = null
    const seq = ++this.fetchSeq
    const run = async (): Promise<void> => {
      try {
        const res = await this.rpc().listRuntimeOverrides(
          create(ListRuntimeOverridesRequestSchema, {
            target: create(NodeTargetSchema, { nodeId: this.nodeId }),
          })
        )
        if (seq !== this.fetchSeq) return
        this.rawByRuntime.clear()
        const mapped: AcpRuntimeOverride[] = []
        for (const item of res.overrides) {
          this.rawByRuntime.set(item.runtimeId, item)
          mapped.push(mapOverrideConfig(item))
        }
        this.overrideList = Object.freeze(mapped)
        this.loaded = true
        this.onChanged()
      } catch (err) {
        if (options?.throwOnError) {
          throw err
        }
        console.warn("[acp] listRuntimeOverrides failed:", err)
      } finally {
        if (this.loadingPromise === p) {
          this.loadingPromise = null
        }
      }
    }
    p = run()
    this.loadingPromise = p
    return p
  }

  private async ensureLoaded(): Promise<void> {
    this.requireConnectV1()
    if (this.loaded) return
    await this.fetchOverrides({ throwOnError: true })
  }

  async upsertOverride(patch: AcpRuntimeOverride): Promise<void> {
    await this.ensureLoaded()
    const rtId = patch.runtimeId.trim()
    if (!rtId) return

    const existing = this.rawByRuntime.get(rtId)
    const directModelsList =
      patch.directModels !== undefined
        ? patch.directModels.map((m) =>
            create(OfficialModelOptionSchema, {
              id: m.id,
              label: m.label || m.id,
              description: m.description ?? "",
              isDefault: m.isDefault ?? false,
              supportedEfforts: m.supportedEfforts ? [...m.supportedEfforts] : [],
              defaultEffort: m.defaultEffort ?? "",
              effortsReported: m.effortsReported ?? false,
            })
          )
        : existing
          ? [...existing.directModels]
          : []

    const nextProto = create(RuntimeOverrideConfigSchema, {
      runtimeId: rtId,
      displayName: patch.displayName ?? existing?.displayName ?? "",
      disabled: patch.disabled ?? existing?.disabled ?? false,
      executablePath:
        patch.executablePath !== undefined
          ? patch.executablePath.trim()
          : (existing?.executablePath ?? ""),
      defaultArgs: existing ? [...existing.defaultArgs] : [],
      extraArgs: patch.extraArgs ? [...patch.extraArgs] : existing ? [...existing.extraArgs] : [],
      extraEnv: patch.extraEnv ? { ...patch.extraEnv } : existing ? { ...existing.extraEnv } : {},
      governanceTier: existing?.governanceTier ?? 0,
      defaultStripNativeTools: existing?.defaultStripNativeTools,
      isCustomClient: existing?.isCustomClient ?? false,
      supportsMcpOverAcp: existing?.supportsMcpOverAcp ?? false,
      supportsGatewayOverride: existing?.supportsGatewayOverride ?? false,
      sortOrder: existing?.sortOrder,
      launchAlias:
        patch.launchAlias !== undefined ? patch.launchAlias.trim() : (existing?.launchAlias ?? ""),
      defaultTrackMode:
        patch.defaultTrackMode !== undefined
          ? toProtoTrackMode(patch.defaultTrackMode)
          : (existing?.defaultTrackMode ?? AgentTrackMode.UNSPECIFIED),
      allowUnsafeCustomConnection:
        patch.allowUnsafeCustomConnection ?? existing?.allowUnsafeCustomConnection ?? false,
      proxyId: patch.proxyId !== undefined ? patch.proxyId.trim() : (existing?.proxyId ?? ""),
      enabledOfficialModels:
        patch.enabledOfficialModels !== undefined
          ? [...patch.enabledOfficialModels]
          : existing
            ? [...existing.enabledOfficialModels]
            : [],
      officialModelsFilterInitialized:
        patch.officialModelsFilterInitialized ?? existing?.officialModelsFilterInitialized ?? false,
      composerVisibleOfficialModels:
        patch.composerVisibleOfficialModels !== undefined
          ? [...patch.composerVisibleOfficialModels]
          : existing
            ? [...existing.composerVisibleOfficialModels]
            : [],
      composerOfficialFilterInitialized:
        patch.composerOfficialFilterInitialized ??
        existing?.composerOfficialFilterInitialized ??
        false,
      directBaseUrl:
        patch.directBaseUrl !== undefined
          ? patch.directBaseUrl.trim()
          : (existing?.directBaseUrl ?? ""),
      directApiKey: patch.directApiKey?.trim() ?? "",
      clearDirectApiKey: patch.clearDirectApiKey ?? false,
      directHeaders: patch.directHeaders
        ? { ...patch.directHeaders }
        : existing
          ? { ...existing.directHeaders }
          : {},
      directModels: directModelsList,
      enabledDirectModels:
        patch.enabledDirectModels !== undefined
          ? [...patch.enabledDirectModels]
          : existing
            ? [...existing.enabledDirectModels]
            : [],
      directModelsFilterInitialized:
        patch.directModelsFilterInitialized ?? existing?.directModelsFilterInitialized ?? false,
      composerVisibleDirectModels:
        patch.composerVisibleDirectModels !== undefined
          ? [...patch.composerVisibleDirectModels]
          : existing
            ? [...existing.composerVisibleDirectModels]
            : [],
      composerDirectFilterInitialized:
        patch.composerDirectFilterInitialized ??
        existing?.composerDirectFilterInitialized ??
        false,
      preserveNativeToolsInGateway:
        patch.preserveNativeToolsInGateway ?? existing?.preserveNativeToolsInGateway,
      disableContextSync:
        patch.disableContextSync ?? existing?.disableContextSync ?? false,
      baseRuntimeId:
        patch.baseRuntimeId !== undefined
          ? patch.baseRuntimeId.trim()
          : (existing?.baseRuntimeId ?? ""),
      iconKey: patch.iconKey !== undefined ? patch.iconKey.trim() : (existing?.iconKey ?? ""),
      customIconUrl:
        patch.customIconUrl !== undefined
          ? patch.customIconUrl.trim()
          : (existing?.customIconUrl ?? ""),
      installSource: pickText(patch.installSource, existing?.installSource),
      installChannel: pickText(patch.installChannel, existing?.installChannel),
      installVersionPin: pickText(patch.installVersionPin, existing?.installVersionPin),
      installMirrorPrefix: pickText(patch.installMirrorPrefix, existing?.installMirrorPrefix),
      installProxyId: pickText(patch.installProxyId, existing?.installProxyId),
      sessionStoreDir: pickText(patch.sessionStoreDir, existing?.sessionStoreDir),
    })

    const res = await this.rpc().upsertRuntimeOverride(
      create(UpsertRuntimeOverrideRequestSchema, {
        meta: this.makeCmdMeta(),
        overrideConfig: nextProto,
      })
    )
    if (res.overrideConfig) {
      this.rawByRuntime.set(rtId, res.overrideConfig)
    }
  }

  /** Drops a deleted override from the local list at once (L49), before the refresh confirms it. */
  dropLocally(runtimeId: string): void {
    this.rawByRuntime.delete(runtimeId)
    if (this.overrideList.some((o) => o.runtimeId === runtimeId)) {
      this.overrideList = Object.freeze(this.overrideList.filter((o) => o.runtimeId !== runtimeId))
    }
  }

  async deleteOverride(runtimeId: string): Promise<void> {
    this.requireConnectV1()
    const rtId = runtimeId.trim()
    if (!rtId) return
    await this.rpc().deleteRuntimeOverride(
      create(DeleteRuntimeOverrideRequestSchema, {
        meta: this.makeCmdMeta(),
        runtimeId: rtId,
      })
    )
    this.rawByRuntime.delete(rtId)
  }

  async getDirectApiKey(runtimeId: string): Promise<string> {
    this.requireConnectV1()
    const rtId = runtimeId.trim()
    if (!rtId) return ""
    const res = await this.rpc().getRuntimeDirectApiKey(
      create(GetRuntimeDirectApiKeyRequestSchema, {
        target: create(NodeTargetSchema, { nodeId: this.nodeId }),
        runtimeId: rtId,
      })
    )
    return res.apiKeyPlaintext || ""
  }
}
