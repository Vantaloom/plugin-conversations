import assert from "node:assert/strict"
import { describe, it } from "node:test"
import { parseConversationLaunchSnapshot, serializeConversationLaunchSnapshot } from "../launch-snapshot"

import {
  type AuditAdapterCatalog,
  auditConversationParameters,
  type AuditFormatters,
} from "./parameter-audit"

// 与 ACP_ADAPTER_CATALOG 同样的数据（真目录带图标组件，单测里加载不了）。
const CATALOG: AuditAdapterCatalog = [
  { runtimeId: "vantaloom", pluginId: "builtin.acp-vantaloom", defaultName: "Vantaloom Agent" },
  { runtimeId: "claude-code", pluginId: "official.acp-claude-code", defaultName: "Claude Code" },
  { runtimeId: "codex", pluginId: "official.acp-codex", defaultName: "Codex" },
  { runtimeId: "antigravity", pluginId: "official.acp-antigravity", defaultName: "Antigravity" },
]

const fmt: AuditFormatters = {
  formatTrack: (t) => t,
  formatAlias: (a) => a || "(none)",
  formatExec: (e) => e || "(auto)",
  formatProxy: (p) => p || "(default)",
  formatNativePolicy: (track, p) => (track !== "custom" ? "locked" : p ? "preserve" : "strip"),
  formatDirectUrl: (u) => u || "(empty)",
  formatDirectOptions: (options) => JSON.stringify(options),
  formatModelScope: ({ activeModel, poolKey, allowedCount }) =>
    `${activeModel || "auto"}@${poolKey}[${allowedCount}]`,
}

describe("auditConversationParameters", () => {
  it("distinguishes frozen defaults from a legacy conversation without direct settings", () => {
    const runtime = "example--one"
    const snapshot = parseConversationLaunchSnapshot(JSON.stringify({
      version: 1, runtimeId: runtime, baseRuntimeId: "example", trackMode: "direct",
      sourceDisplayName: "Test", directOptions: {},
    }))!
    const audit = () => auditConversationParameters({
      record: { id: "conv", title: "Test", runtime, trackMode: "direct",
        launchConfigJson: serializeConversationLaunchSnapshot(snapshot) },
      runtimes: [{ id: runtime, name: "Test", kind: "acp", installed: true, defaultTrackMode: "direct" }],
      overrides: [{ runtimeId: runtime, baseRuntimeId: "example", defaultTrackMode: "direct" }],
      adapterCatalog: [{
        runtimeId: "example", pluginId: "example", defaultName: "Test",
        directSettings: { Editor: () => null, snapshot: () => ({ retries: 0, search: false }) },
      }],
      formatters: fmt,
    })
    const before = audit()
    assert.deepEqual(before.effectiveDirectOptions, {})
    assert.equal(before.driftCount, 1)
    snapshot.directOptions = before.latestDirectOptions
    assert.equal(audit().driftCount, 0)
    delete snapshot.directOptions
    const legacy = audit()
    assert.equal(legacy.driftCount, 0)
    assert.equal(legacy.rows.find((r) => r.id === "directOptions")?.drift, "live_follows")
  })

  it("uses the agent's live direct URL while preserving other frozen parameters", () => {
    const runtime = "claude-code--direct"
    const launchConfigJson = JSON.stringify({
      version: 1, runtimeId: runtime, baseRuntimeId: "claude-code", trackMode: "direct",
      directBaseUrl: "https://old.invalid", proxyId: "frozen",
    })
    const snapshot = parseConversationLaunchSnapshot(launchConfigJson)!
    assert.equal(snapshot.directBaseUrl, "")
    assert.equal("directBaseUrl" in JSON.parse(serializeConversationLaunchSnapshot(snapshot)), false)
    for (const url of ["https://new.invalid", undefined]) {
      const audit = auditConversationParameters({
        record: { id: "conv", title: "Test", runtime, trackMode: "direct", launchConfigJson },
        runtimes: [{ id: runtime, name: "Test", kind: "acp", installed: true, directBaseUrl: "https://cached.invalid" }],
        overrides: [{ runtimeId: runtime, baseRuntimeId: "claude-code", directBaseUrl: url, proxyId: "changed" }],
        adapterCatalog: CATALOG, formatters: fmt,
      })
      const row = audit.rows.find((r) => r.id === "directBaseUrl")
      assert.equal(row?.effectiveValue, url ?? "(empty)")
      assert.equal(row?.provenance, "live_derived")
      assert.equal(row?.drift, "match")
      assert.equal(audit.effectiveProxyId, "frozen")
    }
  })

  it("preserves frozen reclaude parameters and flags drift when latest derived agent changes", () => {
    const frozenJson = JSON.stringify({
      version: 1,
      capturedAtUnixMs: 1796791000000,
      sourceKind: "derived_agent",
      runtimeId: "claude-code--mxfmqumv",
      baseRuntimeId: "claude-code",
      adapterPluginId: "official.acp-claude-code",
      sourceDisplayName: "reclaude",
      trackMode: "official",
      executablePath: "",
      launchAlias: "reclaude",
      proxyId: "px-1",
      preserveNativeToolsInGateway: true,
      directBaseUrl: "",
    })

    const res = auditConversationParameters({
      record: {
        id: "conv-1",
        title: "Test",
        runtime: "claude-code--mxfmqumv",
        runtimeName: "reclaude",
        trackMode: "official",
        launchConfigJson: frozenJson,
      },
      runtimes: [
        {
          id: "claude-code--mxfmqumv",
          baseRuntimeId: "claude-code",
          isDerivedProfile: true,
          name: "reclaude",
          kind: "acp",
          installed: true,
          defaultTrackMode: "custom",
          activeLaunchAlias: "",
          proxyId: "",
        },
      ],
      overrides: [
        {
          runtimeId: "claude-code--mxfmqumv",
          baseRuntimeId: "claude-code",
          displayName: "reclaude",
          defaultTrackMode: "custom",
          launchAlias: "",
          proxyId: "",
        },
      ],
      adapterCatalog: CATALOG,
      formatters: fmt,
    })

    assert.equal(res.hasFrozenSnapshot, true)
    assert.equal(res.effectiveAlias, "reclaude")
    assert.equal(res.effectiveProxyId, "px-1")
    assert.equal(res.driftCount, 3)

    const aliasRow = res.rows.find((r) => r.id === "launchAlias")
    assert.equal(aliasRow?.effectiveValue, "reclaude")
    assert.equal(aliasRow?.latestValue, "(none)")
    assert.equal(aliasRow?.provenance, "frozen_derived")
    assert.equal(aliasRow?.drift, "mismatch_derived")
  })

  it("H1: an agent whose native tools are locked (Antigravity) keeps them even if its snapshot says strip", () => {
    const res = auditConversationParameters({
      record: {
        id: "conv-agy",
        title: "Test",
        runtime: "antigravity--abc",
        runtimeName: "agy",
        trackMode: "custom",
        launchConfigJson: JSON.stringify({
          version: 1,
          capturedAtUnixMs: 1796791000000,
          sourceKind: "derived_agent",
          runtimeId: "antigravity--abc",
          baseRuntimeId: "antigravity",
          adapterPluginId: "official.acp-antigravity",
          sourceDisplayName: "agy",
          trackMode: "custom",
          executablePath: "",
          launchAlias: "",
          proxyId: "",
          preserveNativeToolsInGateway: false,
          directBaseUrl: "",
        }),
      },
      runtimes: [
        {
          id: "antigravity--abc",
          baseRuntimeId: "antigravity",
          isDerivedProfile: true,
          name: "agy",
          kind: "acp",
          installed: true,
          defaultTrackMode: "custom",
          nativeToolsLocked: true,
        },
      ],
      overrides: [],
      adapterCatalog: CATALOG,
      formatters: fmt,
    })
    assert.equal(res.nativeToolsLocked, true)
    assert.equal(res.effectivePreserveNative, true)
  })

  it("reports legacy unfrozen conversations honestly as following live global config", () => {
    const res = auditConversationParameters({
      record: {
        id: "c-legacy",
        title: "Legacy",
        runtime: "claude-code",
        runtimeName: "Claude Code",
        trackMode: "official",
      },
      runtimes: [
        {
          id: "claude-code",
          name: "Claude Code",
          kind: "acp",
          installed: true,
          defaultTrackMode: "official",
          activeLaunchAlias: "",
        },
      ],
      overrides: [],
      adapterCatalog: CATALOG,
      formatters: fmt,
    })

    assert.equal(res.hasFrozenSnapshot, false)
    const aliasRow = res.rows.find((r) => r.id === "launchAlias")
    assert.equal(aliasRow?.provenance, "live_global")
    assert.equal(aliasRow?.drift, "live_follows")
  })

  it("treats user-created custom Vantaloom agents (vantaloom--*) as full derived profiles", () => {
    const frozenJson = JSON.stringify({
      version: 1,
      capturedAtUnixMs: 1796792000000,
      sourceKind: "derived_agent",
      runtimeId: "vantaloom--mxfvtl1",
      baseRuntimeId: "vantaloom",
      adapterPluginId: "builtin.acp-vantaloom",
      sourceDisplayName: "Voo 助手",
      trackMode: "custom",
      executablePath: "",
      launchAlias: "",
      proxyId: "",
      preserveNativeToolsInGateway: true,
      directBaseUrl: "",
    })

    const res = auditConversationParameters({
      record: {
        id: "conv-vtl-custom",
        title: "Custom Vtl",
        runtime: "vantaloom--mxfvtl1",
        runtimeName: "Voo 助手",
        trackMode: "custom",
        launchConfigJson: frozenJson,
      },
      runtimes: [
        {
          id: "vantaloom--mxfvtl1",
          baseRuntimeId: "vantaloom",
          isDerivedProfile: true,
          name: "Voo 助手",
          kind: "builtin",
          installed: true,
          defaultTrackMode: "custom",
        },
      ],
      overrides: [
        {
          runtimeId: "vantaloom--mxfvtl1",
          baseRuntimeId: "vantaloom",
          displayName: "Voo 助手",
          defaultTrackMode: "custom",
        },
      ],
      adapterCatalog: CATALOG,
      formatters: fmt,
    })

    assert.equal(res.sourceKind, "derived_agent")
    assert.equal(res.adapterPluginId, "builtin.acp-vantaloom")
    assert.equal(res.hasFrozenSnapshot, true)
    assert.equal(res.driftCount, 0)
  })
})
