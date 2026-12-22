import assert from "node:assert/strict"
import { describe, it } from "node:test"

import {
  computeAcpComposerModelState,
  filterTwoStageRuntimeModels,
  pickPoolEffort,
  resolveAcpPoolEffortSpec,
} from "./model-gating"

describe("ACP composer 3-pool strict isolation", () => {
  const officialModels = [
    { id: "sub/model-pro", label: "Model Pro", isDefault: true },
    { id: "sub/model-fast", label: "Model Fast" },
  ]
  const directModels = [
    { id: "direct/claude-sonnet-4-6", label: "Claude Sonnet 4.6 (Direct)" },
  ]
  const gatewayModels = [
    { id: "ch_1::deepseek-v3", label: "DeepSeek V3 (Gateway)" },
    { id: "ch_2::gpt-5.4", label: "GPT-5.4 (Gateway)" },
  ]

  it("isolates Gateway conversations strictly to global Model Channels without falling back to [0] when unselected or cross-pool", () => {
    const res = computeAcpComposerModelState({
      supportsOfficial: true,
      supportsDirect: true,
      trackMode: "custom",
      officialModels,
      directModels,
      customModels: gatewayModels,
      currentModelId: "sub/model-pro",
    })

    assert.equal(res.activePool, "custom")
    assert.equal(res.isOfficial, false)
    assert.equal(res.isDirect, false)
    assert.deepEqual(
      res.options.map((o) => o.id),
      ["ch_1::deepseek-v3", "ch_2::gpt-5.4"]
    )
    assert.equal(res.effectiveModelId, undefined)

    const unselected = computeAcpComposerModelState({
      supportsOfficial: true,
      supportsDirect: true,
      trackMode: "custom",
      officialModels,
      directModels,
      customModels: gatewayModels,
      currentModelId: "",
    })
    assert.equal(unselected.effectiveModelId, undefined)

    const explicitPick = computeAcpComposerModelState({
      supportsOfficial: true,
      supportsDirect: true,
      trackMode: "custom",
      officialModels,
      directModels,
      customModels: gatewayModels,
      currentModelId: "ch_2::gpt-5.4",
    })
    assert.equal(explicitPick.effectiveModelId, "ch_2::gpt-5.4")
  })

  it("isolates Official Subscription conversations: uses CLI-reported isDefault only when unselected, never falling back to [0] or overriding stale/disabled selections", () => {
    const freshOfficial = computeAcpComposerModelState({
      supportsOfficial: true,
      supportsDirect: true,
      trackMode: "official",
      officialModels,
      directModels,
      customModels: gatewayModels,
      currentModelId: "",
    })

    assert.equal(freshOfficial.activePool, "official")
    assert.equal(freshOfficial.isOfficial, true)
    assert.deepEqual(
      freshOfficial.options.map((o) => o.id),
      ["sub/model-pro", "sub/model-fast"]
    )
    assert.equal(freshOfficial.effectiveModelId, "sub/model-pro")

    // Stale or unchecked model ID must become unselected (undefined), never silently jump to sub/model-pro or [0]
    const staleOfficial = computeAcpComposerModelState({
      supportsOfficial: true,
      supportsDirect: true,
      trackMode: "official",
      officialModels,
      directModels,
      customModels: gatewayModels,
      currentModelId: "ch_1::deepseek-v3",
    })
    assert.equal(staleOfficial.effectiveModelId, undefined)

    // When no enabled official model reports isDefault: true, fresh session stays unselected (never filtered[0])
    const noDefaultOfficial = computeAcpComposerModelState({
      supportsOfficial: true,
      supportsDirect: true,
      trackMode: "official",
      officialModels,
      directModels,
      customModels: gatewayModels,
      allowedModelIds: ["sub/model-fast"],
      currentModelId: "",
    })
    assert.deepEqual(
      noDefaultOfficial.options.map((o) => o.id),
      ["sub/model-fast"]
    )
    assert.equal(noDefaultOfficial.effectiveModelId, undefined)
  })

  it("isolates Dedicated Direct conversations strictly without falling back to [0] or isDefault", () => {
    const res = computeAcpComposerModelState({
      supportsOfficial: true,
      supportsDirect: true,
      trackMode: "direct",
      officialModels,
      directModels: [{ id: "direct/claude-sonnet-4-6", label: "Claude Sonnet 4.6 (Direct)", isDefault: true }],
      customModels: gatewayModels,
      currentModelId: "",
    })

    assert.equal(res.activePool, "direct")
    assert.equal(res.isDirect, true)
    assert.deepEqual(
      res.options.map((o) => o.id),
      ["direct/claude-sonnet-4-6"]
    )
    assert.equal(res.effectiveModelId, undefined)

    const picked = computeAcpComposerModelState({
      supportsOfficial: true,
      supportsDirect: true,
      trackMode: "direct",
      officialModels,
      directModels,
      customModels: gatewayModels,
      currentModelId: "direct/claude-sonnet-4-6",
    })
    assert.equal(picked.effectiveModelId, "direct/claude-sonnet-4-6")
  })

  it("treats explicit empty allowedModelIds: [] as 0 allowed models across all pools (never 100%)", () => {
    const officialEmpty = computeAcpComposerModelState({
      supportsOfficial: true,
      supportsDirect: true,
      trackMode: "official",
      officialModels,
      directModels,
      customModels: gatewayModels,
      allowedModelIds: [],
      currentModelId: "sub/model-pro",
    })
    assert.equal(officialEmpty.activePool, "official")
    assert.deepEqual(officialEmpty.options, [])
    assert.equal(officialEmpty.effectiveModelId, undefined)

    const directEmpty = computeAcpComposerModelState({
      supportsOfficial: true,
      supportsDirect: true,
      trackMode: "direct",
      officialModels,
      directModels,
      customModels: gatewayModels,
      allowedModelIds: [],
      currentModelId: "direct/claude-sonnet-4-6",
    })
    assert.equal(directEmpty.activePool, "direct")
    assert.deepEqual(directEmpty.options, [])
    assert.equal(directEmpty.effectiveModelId, undefined)

    const customEmpty = computeAcpComposerModelState({
      supportsOfficial: true,
      supportsDirect: true,
      trackMode: "custom",
      officialModels,
      directModels,
      customModels: gatewayModels,
      allowedModelIds: [],
      currentModelId: "ch_1::deepseek-v3",
    })
    assert.equal(customEmpty.activePool, "custom")
    assert.deepEqual(customEmpty.options, [])
    assert.equal(customEmpty.effectiveModelId, undefined)
  })

  it("never breaches locked official or direct pool into custom gateway pool when runtime support flags are false", () => {
    const lockedOfficial = computeAcpComposerModelState({
      supportsOfficial: false,
      supportsDirect: false,
      trackMode: "official",
      officialModels,
      directModels,
      customModels: gatewayModels,
      currentModelId: "sub/model-pro",
    })
    assert.equal(lockedOfficial.activePool, "official")
    assert.equal(lockedOfficial.isOfficial, true)
    assert.deepEqual(lockedOfficial.options, [])
    assert.equal(lockedOfficial.effectiveModelId, undefined)

    const lockedDirect = computeAcpComposerModelState({
      supportsOfficial: false,
      supportsDirect: false,
      trackMode: "direct",
      officialModels,
      directModels,
      customModels: gatewayModels,
      currentModelId: "direct/claude-sonnet-4-6",
    })
    assert.equal(lockedDirect.activePool, "direct")
    assert.equal(lockedDirect.isDirect, true)
    assert.deepEqual(lockedDirect.options, [])
    assert.equal(lockedDirect.effectiveModelId, undefined)
  })

  it("enforces strict two-stage progressive model funnel (ACP Settings -> AvailableModelsDialog -> Composer)", () => {
    const pulled = [
      { id: "default", label: "Default (recommended)", isDefault: true },
      { id: "opus", label: "Opus 5.5" },
      { id: "sonnet", label: "Sonnet 5.5" },
      { id: "haiku", label: "Haiku 5.5" },
    ]
    const res = filterTwoStageRuntimeModels({
      allModels: pulled,
      stage1Initialized: true,
      stage1EnabledIds: ["default", "opus", "sonnet"],
      stage2Initialized: true,
      stage2VisibleIds: ["default", "opus", "haiku"],
    })
    assert.deepEqual(
      res.stage1Models.map((m) => m.id),
      ["default", "opus", "sonnet"]
    )
    assert.deepEqual(
      res.composerModels.map((m) => m.id),
      ["default", "opus"]
    )
  })

  it("resolves ACP thinking effort levels via ACP_AGENT_KINDS plugin declarations and model-family fallbacks", () => {
    const kinds = [
      {
        runtimeId: "claude-code",
        resolvePoolEffort: (modelId: string) => {
          const mid = modelId.trim().toLowerCase()
          if (mid.includes("haiku")) return { levels: ["low", "medium", "high"], defaultLevel: "medium" }
          return { levels: ["low", "medium", "high", "xhigh", "max"], defaultLevel: "high" }
        },
      },
      {
        runtimeId: "codex",
        resolvePoolEffort: () => ({ levels: ["low", "medium", "high", "xhigh"], defaultLevel: "medium" }),
      },
      {
        runtimeId: "antigravity",
        resolvePoolEffort: (modelId: string) =>
          modelId.includes("flash-lite") ? { levels: [] } : { levels: ["low", "medium", "high"], defaultLevel: "high" },
      },
    ]

    const claudeDefault = resolveAcpPoolEffortSpec("claude-code", undefined, "default", undefined, kinds)
    assert.deepEqual(claudeDefault, {
      levels: ["low", "medium", "high", "xhigh", "max"],
      defaultLevel: "high",
    })

    const derivedClaude = resolveAcpPoolEffortSpec("claude-code--cc1", "claude-code", "default", undefined, kinds)
    assert.deepEqual(derivedClaude, {
      levels: ["low", "medium", "high", "xhigh", "max"],
      defaultLevel: "high",
    })

    const claudeHaiku = resolveAcpPoolEffortSpec("claude-code", undefined, "haiku", undefined, kinds)
    assert.deepEqual(claudeHaiku, {
      levels: ["low", "medium", "high"],
      defaultLevel: "medium",
    })

    const codexGpt = resolveAcpPoolEffortSpec("codex", undefined, "gpt-5.4", undefined, kinds)
    assert.deepEqual(codexGpt, {
      levels: ["low", "medium", "high", "xhigh"],
      defaultLevel: "medium",
    })

    const agyGemini = resolveAcpPoolEffortSpec("antigravity", undefined, "gemini-2.5-pro", undefined, kinds)
    assert.deepEqual(agyGemini, {
      levels: ["low", "medium", "high"],
      defaultLevel: "high",
    })

    // Without agentKinds (e.g. custom ACP client), generic model-family fallback still works, while "default" does not guess a vendor
    assert.equal(resolveAcpPoolEffortSpec("custom-client", undefined, "default", undefined, []), null)
    assert.deepEqual(resolveAcpPoolEffortSpec("custom-client", undefined, "gpt-5.4", undefined, []), {
      levels: ["low", "medium", "high", "xhigh"],
      defaultLevel: "medium",
    })
  })
})

describe("L87 official levels come from the agent", () => {
  // A guess table that would be wrong for every agy family below.
  const kinds = [
    {
      runtimeId: "antigravity",
      resolvePoolEffort: () => ({ levels: ["low", "medium", "high"], defaultLevel: "high" }),
    },
  ]

  it("uses the levels and default the agent reported, never the guess table", () => {
    const neon = {
      id: "gemini-4-neon",
      label: "Gemini 4 Neon",
      supportedEfforts: ["low", "medium", "high", "xhigh"],
      defaultEffort: "high",
      effortsReported: true,
    }
    assert.deepEqual(resolveAcpPoolEffortSpec("antigravity", undefined, neon.id, neon, kinds), {
      levels: ["low", "medium", "high", "xhigh"],
      defaultLevel: "high",
    })
    const carbon = {
      id: "gemini-4-carbon",
      label: "Gemini 4 Carbon",
      supportedEfforts: ["low", "medium", "high"],
      defaultEffort: "medium",
      effortsReported: true,
    }
    assert.deepEqual(resolveAcpPoolEffortSpec("antigravity--agy2", "antigravity", carbon.id, carbon, kinds), {
      levels: ["low", "medium", "high"],
      defaultLevel: "medium",
    })
  })

  it("reported without levels means no levels, not a guess", () => {
    const lite = { id: "gemini-3.1-flash-lite", label: "Lite", effortsReported: true }
    assert.deepEqual(resolveAcpPoolEffortSpec("antigravity", undefined, lite.id, lite, kinds), {
      levels: [],
      defaultLevel: undefined,
    })
    // Same model name a guess table knows: still no guess.
    const gpt = { id: "gpt-5.4", label: "GPT", effortsReported: true }
    assert.deepEqual(resolveAcpPoolEffortSpec("custom-client", undefined, gpt.id, gpt, []), {
      levels: [],
      defaultLevel: undefined,
    })
  })

  it("no reported default (Claude Code) leaves the default open; a default outside the levels is dropped", () => {
    const sonnet = {
      id: "sonnet",
      label: "Sonnet",
      supportedEfforts: ["low", "medium", "high", "xhigh", "max"],
      effortsReported: true,
    }
    assert.deepEqual(resolveAcpPoolEffortSpec("claude-code", undefined, "sonnet", sonnet, []), {
      levels: ["low", "medium", "high", "xhigh", "max"],
      defaultLevel: undefined,
    })
    const odd = { id: "m", label: "m", supportedEfforts: ["low"], defaultEffort: "high", effortsReported: true }
    assert.equal(resolveAcpPoolEffortSpec("codex", undefined, "m", odd, [])?.defaultLevel, undefined)
  })

  it("only unreported models are guessed", () => {
    const stale = { id: "gemini-4-neon", label: "Gemini 4 Neon" }
    assert.deepEqual(resolveAcpPoolEffortSpec("antigravity", undefined, stale.id, stale, kinds), {
      levels: ["low", "medium", "high"],
      defaultLevel: "high",
    })
  })

  it("switching models keeps a level the new model offers and otherwise takes its default", () => {
    const neon = ["low", "medium", "high", "xhigh"]
    const carbon = ["low", "medium", "high"]
    // xhigh on Neon, switch to Carbon (no xhigh): Carbon's default.
    assert.equal(pickPoolEffort(carbon, "xhigh", "medium"), "medium")
    // A level both have is kept.
    assert.equal(pickPoolEffort(carbon, "low", "medium"), "low")
    assert.equal(pickPoolEffort(neon, "xhigh", "high"), "xhigh")
    // Nothing picked yet: the model's default.
    assert.equal(pickPoolEffort(neon, undefined, "high"), "high")
    // No default reported (Claude Code): high, then medium, then the first level.
    assert.equal(pickPoolEffort(["low", "medium", "high", "max"], "xhigh", undefined), "high")
    assert.equal(pickPoolEffort(["low", "medium"], "max", undefined), "medium")
    assert.equal(pickPoolEffort(["minimal", "low"], "max", undefined), "minimal")
    // A model without levels: none.
    assert.equal(pickPoolEffort([], "high", "high"), "")
  })
})
