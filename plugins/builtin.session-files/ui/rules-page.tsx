// 快照规则设置页：「哪些文件进命令快照与 diff」是一份数据文件（<数据目录>/session-files/snapshot-rules.json）。
// 上面几项是常用开关，下面是整份数据文件（内置排除清单按技术栈分组也在里面）；两处改的是同一份文字，保存时后端校验，
// 校验不过不写、点名那条坏规则。

import * as React from "react"
import { FileSlidersIcon, RotateCcwIcon, SaveIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { CodeEditor } from "@vantaloom/ui/components/code-editor"
import { NumberInput } from "@vantaloom/ui/components/number-input"
import { toast } from "@vantaloom/ui/components/sonner"
import { Switch } from "@vantaloom/ui/components/switch"
import { useWorkbench } from "@vantaloom/workbench-kernel"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { SnapshotRulesClient, type SnapshotRules } from "./service/snapshot-rules-client"

interface RuleSettings {
  useBuiltin: boolean
  useGitignore: boolean
  extraExcludes: string[]
  keepPatterns: string[]
  maxFileMB: number
}

function parseSettings(text: string): { settings?: RuleSettings; error?: string } {
  try {
    const data = JSON.parse(text) as { settings?: RuleSettings }
    if (!data || typeof data !== "object" || !data.settings) return { error: "settings" }
    return { settings: data.settings }
  } catch (err) {
    return { error: err instanceof Error ? err.message : String(err) }
  }
}

function withSettings(text: string, patch: Partial<RuleSettings>): string {
  const data = JSON.parse(text) as { settings: RuleSettings }
  data.settings = { ...data.settings, ...patch }
  return `${JSON.stringify(data, null, 2)}\n`
}

const toLines = (list: string[] | undefined) => (list ?? []).join("\n")
const fromLines = (text: string) =>
  text
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean)

export function SnapshotRulesPage() {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const client = React.useMemo(() => new SnapshotRulesClient(ctx), [ctx])
  const [loaded, setLoaded] = React.useState<SnapshotRules | null>(null)
  const [loadError, setLoadError] = React.useState<string | null>(null)
  const [text, setText] = React.useState("")
  const [saving, setSaving] = React.useState(false)
  const [sizeInvalid, setSizeInvalid] = React.useState(false)

  React.useEffect(() => {
    let disposed = false
    client
      .getRules()
      .then((rules) => {
        if (disposed) return
        setLoaded(rules)
        setText(rules.rulesJson)
      })
      .catch((err: unknown) => !disposed && setLoadError(err instanceof Error ? err.message : String(err)))
    return () => {
      disposed = true
    }
  }, [client])

  const parsed = React.useMemo(() => parseSettings(text), [text])
  const settings = parsed.settings
  // 重置、或者改了下面的数据文件：框里换成新的数，之前打错的不算了。
  React.useEffect(() => setSizeInvalid(false), [settings?.maxFileMB])
  const dirty = loaded !== null && text !== loaded.rulesJson
  const patch = (p: Partial<RuleSettings>) => setText((cur) => withSettings(cur, p))

  const save = async () => {
    setSaving(true)
    try {
      const normalized = await client.saveRules(text)
      setLoaded((cur) => (cur ? { ...cur, rulesJson: normalized } : cur))
      setText(normalized)
      toast(_t("rules.saved"))
    } catch (err) {
      toast.error(_t("rules.saveFailed", { error: err instanceof Error ? err.message : String(err) }))
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="flex flex-col gap-4">
      <section className="overflow-hidden rounded-xl border border-border">
        <div className="flex h-11 items-center justify-between gap-3 border-b border-border px-4">
          <h3 className="flex items-center gap-2 text-body font-semibold text-foreground [&_svg]:size-4 [&_svg]:text-muted-foreground">
            <FileSlidersIcon />
            {_t("rules.title")}
          </h3>
          <div className="flex items-center gap-1.5">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!loaded || text === loaded.defaultRulesJson}
              onClick={() => loaded && setText(loaded.defaultRulesJson)}
            >
              <RotateCcwIcon />
              {_t("rules.reset")}
            </Button>
            <Button type="button" size="sm" disabled={!dirty || saving || sizeInvalid || Boolean(parsed.error)} onClick={() => void save()}>
              <SaveIcon />
              {_t("rules.save")}
            </Button>
          </div>
        </div>
        {loadError ? (
          <p className="px-4 py-3 text-label text-destructive">{loadError}</p>
        ) : !loaded ? (
          <p className="px-4 py-3 text-label text-muted-foreground">{_t("rules.loading")}</p>
        ) : (
          <div className="flex flex-col">
            <Row label={_t("rules.useBuiltin")}>
              <Switch
                checked={settings?.useBuiltin ?? false}
                disabled={!settings}
                onCheckedChange={(useBuiltin) => patch({ useBuiltin })}
              />
            </Row>
            <Row label={_t("rules.useGitignore")}>
              <Switch
                checked={settings?.useGitignore ?? false}
                disabled={!settings}
                onCheckedChange={(useGitignore) => patch({ useGitignore })}
              />
            </Row>
            <Row label={_t("rules.maxFileMB")}>
              <NumberInput
                aria-label={_t("rules.maxFileMB")}
                value={settings?.maxFileMB ?? null}
                min={1}
                max={64}
                disabled={!settings}
                onValueChange={(maxFileMB) => {
                  setSizeInvalid(Number.isNaN(maxFileMB))
                  if (!Number.isNaN(maxFileMB)) patch({ maxFileMB })
                }}
                className="w-20"
              />
            </Row>
            <PatternField
              label={_t("rules.extraExcludes")}
              hint={_t("rules.patternsHint")}
              disabled={!settings}
              value={toLines(settings?.extraExcludes)}
              onChange={(value) => patch({ extraExcludes: fromLines(value) })}
            />
            <PatternField
              label={_t("rules.keepPatterns")}
              hint={_t("rules.patternsHint")}
              disabled={!settings}
              value={toLines(settings?.keepPatterns)}
              onChange={(value) => patch({ keepPatterns: fromLines(value) })}
            />
            <div className="flex flex-col gap-2 px-4 py-3">
              <div className="flex items-center justify-between gap-3 text-label">
                <span className="text-foreground">{_t("rules.dataFile")}</span>
                <span className="min-w-0 truncate font-mono text-caption text-muted-foreground">{loaded.path}</span>
              </div>
              <CodeEditor
                value={text}
                onChange={setText}
                language="json"
                minRows={16}
                maxRows={24}
                aria-label={_t("rules.dataFile")}
              />
              {parsed.error ? <p className="text-label text-destructive">{_t("rules.invalidJson", { error: parsed.error })}</p> : null}
            </div>
          </div>
        )}
      </section>
    </div>
  )
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex min-h-11 items-center justify-between gap-3 border-b border-border/60 px-4 py-2 text-label">
      <span className="text-foreground">{label}</span>
      {children}
    </div>
  )
}

function PatternField({
  label,
  hint,
  value,
  disabled,
  onChange,
}: {
  label: string
  hint: string
  value: string
  disabled: boolean
  onChange: (value: string) => void
}) {
  // 边打边改会把空行吃掉：本地留一份原文，失焦时才写回。
  const [draft, setDraft] = React.useState(value)
  React.useEffect(() => setDraft(value), [value])
  return (
    <div className="flex flex-col gap-1.5 border-b border-border/60 px-4 py-3 text-label">
      <Hint label={hint} side="top">
        <span className="self-start text-foreground">{label}</span>
      </Hint>
      <CodeEditor
        value={draft}
        onChange={setDraft}
        onBlur={onChange}
        language="text"
        minRows={3}
        maxRows={10}
        placeholder={"dist/\n*.log"}
        disabled={disabled}
        aria-label={label}
      />
    </div>
  )
}
