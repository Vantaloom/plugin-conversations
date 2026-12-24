import * as React from "react"
import { CheckIcon, CopyIcon, RefreshCwIcon, XIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { Input } from "@vantaloom/ui/components/input"
import { cn } from "@vantaloom/ui/lib/utils"

import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { MenuCheckBox } from "@vantaloom/plugin-sdk/shared/menu"
import { type ModelIconComponent, RecognizedModelIcon } from "@vantaloom/plugin-sdk/plugins/model-gateway/model-icon"

import type { AcpOfficialModel, AgentRuntime } from "../../modules/acp/api"
import { NS } from "../i18n"
import { claudeDirectPreview } from "./direct-url"
import { AdapterFieldRow } from "./adapter-card"

export function DirectEndpointFields({
  runtime,
  directProtocol,
  directUrl,
  onDirectUrlChange,
  onCommitCredentials,
  directKey,
  onDirectKeyChange,
  copiedDirectKey,
  onCopyDirectKey,
  manualModelInput,
  onManualModelInputChange,
  onAddDirectModels,
  probing,
  onPullModels,
  directModels,
  checkedDirectSet,
  onToggleDirectModel,
  onRemoveDirectModel,
  defaultModelIcon,
}: {
  directProtocol?: string
  runtime: AgentRuntime | undefined
  directUrl: string
  onDirectUrlChange: (val: string) => void
  onCommitCredentials: () => void
  directKey: string
  onDirectKeyChange: (val: string) => void
  copiedDirectKey: boolean
  onCopyDirectKey: () => void
  manualModelInput: string
  onManualModelInputChange: (val: string) => void
  onAddDirectModels: () => void
  probing: boolean
  onPullModels: () => void
  directModels: readonly AcpOfficialModel[]
  checkedDirectSet: ReadonlySet<string>
  onToggleDirectModel: (id: string) => void
  onRemoveDirectModel: (id: string) => void
  defaultModelIcon: ModelIconComponent | undefined
}) {
  const _t = useT(NS)
  const urlInput = React.useRef<HTMLInputElement>(null)
  const keyInput = React.useRef<HTMLInputElement>(null)
  // Tab or click between the two fields without publishing a half-edited pair.
  const commitOnLeave = (e: React.FocusEvent<HTMLInputElement>) => {
    if (e.relatedTarget && (e.relatedTarget === urlInput.current || e.relatedTarget === keyInput.current)) return
    onCommitCredentials()
  }
  const preview = directProtocol === "anthropic-messages"
    ? claudeDirectPreview(directUrl) : runtime?.directNormalizedUrl

  return (
    <>
      <AdapterFieldRow>
        <div className="flex min-w-0 items-baseline gap-2.5">
          <span className="shrink-0 text-body text-foreground">
            {_t("adapter.directUrlLabel")}
          </span>
          {preview ? (
            <span className="min-w-0 truncate font-mono text-caption text-muted-foreground">
              {preview}
            </span>
          ) : null}
        </div>
        <Input
          ref={urlInput}
          value={directUrl}
          onChange={(e) => onDirectUrlChange(e.target.value)}
          onBlur={commitOnLeave}
          onKeyDown={(e) => {
            if (e.key === "Enter") e.currentTarget.blur()
          }}
          placeholder={_t("adapter.directUrlPlaceholder")}
          className="h-8 w-80 font-mono text-label"
        />
      </AdapterFieldRow>

      <AdapterFieldRow>
        <span className="text-body text-foreground">{_t("adapter.directKeyLabel")}</span>
        <div className="flex items-center gap-1.5">
          <Input
            ref={keyInput}
            type="password"
            value={directKey}
            onChange={(e) => onDirectKeyChange(e.target.value)}
            onBlur={commitOnLeave}
            onKeyDown={(e) => {
              if (e.key === "Enter") e.currentTarget.blur()
            }}
            placeholder={
              runtime?.directHasApiKey
                ? _t("adapter.directKeySavedPlaceholder", {
                    masked: runtime.directApiKeyMasked || "••••",
                  })
                : _t("adapter.directKeyPlaceholder")
            }
            className="h-8 w-80 font-mono text-label"
          />
          <Hint
            label={
              copiedDirectKey ? _t("adapter.directCopiedKey") : _t("adapter.directCopyKey")
            }
            side="top"
          >
            <button
              type="button"
              aria-label={_t("adapter.directCopyKey")}
              disabled={!runtime?.directHasApiKey && !directKey.trim()}
              onClick={onCopyDirectKey}
              className="vtl-press grid size-8 shrink-0 place-items-center rounded-lg border border-border bg-background text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:pointer-events-none disabled:opacity-40"
            >
              {copiedDirectKey ? (
                <CheckIcon className="size-4 text-success-ink" />
              ) : (
                <CopyIcon className="size-4" />
              )}
            </button>
          </Hint>
        </div>
      </AdapterFieldRow>

      <AdapterFieldRow>
        <span className="shrink-0 text-body text-foreground">
          {_t("adapter.modelsHeaderDirect")}
        </span>
        <div className="flex min-w-0 flex-1 items-center justify-end gap-1.5">
          <Input
            value={manualModelInput}
            onChange={(e) => onManualModelInputChange(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault()
                onAddDirectModels()
              }
            }}
            placeholder={_t("adapter.directAddModelPlaceholder")}
            className="h-8 max-w-60 font-mono text-label"
          />
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={!manualModelInput.trim()}
            onClick={onAddDirectModels}
          >
            {_t("adapter.directAddModelBtn")}
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={probing || !directUrl.trim()}
            onClick={onPullModels}
          >
            <RefreshCwIcon className={cn(probing && "animate-spin")} />
            {probing ? _t("adapter.pullingModels") : _t("adapter.pullModels")}
          </Button>
        </div>
      </AdapterFieldRow>

      {directModels.length === 0 ? (
        <AdapterFieldRow className="justify-center text-body text-muted-foreground">
          {_t("adapter.noDirectModels")}
        </AdapterFieldRow>
      ) : (
        <div className="flex max-h-64 flex-col overflow-y-auto p-1.5">
          {directModels.map((model) => {
            const checked = checkedDirectSet.has(model.id)
            return (
              <div
                key={model.id}
                className="flex h-8 items-center justify-between gap-2 rounded-lg px-3 text-body transition-colors hover:bg-muted/60"
              >
                <button
                  type="button"
                  onClick={() => onToggleDirectModel(model.id)}
                  className="flex min-w-0 flex-1 items-center justify-between gap-3 text-left"
                >
                  <span className="flex min-w-0 items-center gap-2 text-foreground">
                    <RecognizedModelIcon
                      modelId={model.id}
                      defaultModelIcon={defaultModelIcon}
                      className="size-3.5"
                    />
                    <span className="truncate">{model.label || model.id}</span>
                  </span>
                  <span className="max-w-52 truncate font-mono text-label text-muted-foreground">
                    {model.id}
                  </span>
                </button>
                <div className="flex shrink-0 items-center gap-2">
                  <Hint label={_t("adapter.removeDirectModel")} side="top">
                    <button
                      type="button"
                      aria-label={_t("adapter.removeDirectModel")}
                      onClick={() => onRemoveDirectModel(model.id)}
                      className="grid size-6 place-items-center rounded-md text-muted-foreground transition-colors hover:bg-destructive/10 hover:text-destructive"
                    >
                      <XIcon className="size-3.5" />
                    </button>
                  </Hint>
                  <button
                    type="button"
                    aria-label={model.id}
                    onClick={() => onToggleDirectModel(model.id)}
                    className="flex items-center"
                  >
                    <MenuCheckBox checked={checked} />
                  </button>
                </div>
              </div>
            )
          })}
        </div>
      )}
    </>
  )
}
