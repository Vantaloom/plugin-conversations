import * as React from "react"

import {
  formatAttachmentBytes,
  readFileAsStrictText,
} from "@vantaloom/ui/lib/attachment-bytes"
import type {
  AgentInputAttachment,
  AgentInputOption,
} from "./types"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

function useControllableString({
  value,
  defaultValue = "",
  onChange,
}: {
  value?: string
  defaultValue?: string
  onChange?: (value: string) => void
}) {
  const [internalValue, setInternalValue] = React.useState(defaultValue)
  const currentValue = value ?? internalValue

  const setValue = React.useCallback(
    (nextValue: string) => {
      if (value === undefined) {
        setInternalValue(nextValue)
      }
      onChange?.(nextValue)
    },
    [onChange, value]
  )

  return [currentValue, setValue] as const
}

function optionText(option?: AgentInputOption) {
  if (!option) return undefined
  if (typeof option.label === "string" || typeof option.label === "number") {
    return String(option.label)
  }

  return option.id
}

/** 菜单项名字前的灰色前缀（渠道名）连同分隔点。 */
function optionPrefixText(prefix: string) {
  return `${prefix} · `
}

/** 带前缀的全名（「渠道 · 模型」），给触发按钮的提示气泡用；没有前缀就是名字本身。 */
function optionFullText(option?: AgentInputOption) {
  const text = optionText(option)
  if (!text || !option?.prefix) return text
  return optionPrefixText(option.prefix) + text
}

function formatTokens(value: number) {
  // Guard against NaN / non-finite / negative inputs so the indicator never
  // renders garbage (e.g. a malformed context-length seeping through as the max).
  const safe = Number.isFinite(value) ? Math.max(0, value) : 0
  if (safe >= 1_000_000) {
    return `${(safe / 1_000_000).toFixed(safe >= 10_000_000 ? 0 : 1)}m`
  }
  if (safe >= 1_000) {
    return `${Math.round(safe / 1_000)}k`
  }

  return safe.toLocaleString()
}

function readFileAsDataURL(file: File): Promise<string> {
  return new Promise((resolve) => {
    const reader = new FileReader()
    reader.onload = () =>
      resolve(typeof reader.result === "string" ? reader.result : "")
    reader.onerror = () => resolve("")
    reader.readAsDataURL(file)
  })
}

/** 这条附件还发不出去吗（上传中 / 等待上传 / 上传失败）。 */
function attachmentBlocksSend(attachment: AgentInputAttachment): boolean {
  return attachment.upload !== undefined
}

// 下一个可用的位置标记 label：pic_* 与 file_* 各自独立计数，扫描现有附件取最大
// 序号 +1（删除不回填，避免正文里旧 token 被重指）。
function nextAttachmentLabel(
  prefix: "pic" | "file",
  existing: AgentInputAttachment[]
): string {
  let max = 0
  for (const att of existing) {
    const m = att.label?.match(/^(pic|file)_(\d+)$/)
    if (m && m[1] === prefix) {
      max = Math.max(max, Number.parseInt(m[2] ?? "0", 10))
    }
  }
  return `${prefix}_${max + 1}`
}

/**
 * File[] → composer 附件。粘贴、拖入、以及宿主自己的「添加附件」按钮走的是
 * 同一条摄取：图片读成 data URL；其余文件在能上传的宿主里变成「等待上传」的
 * workspace 附件（原始字节由宿主传到属主机器，见 types 的 uploadId），不能上传
 * 的宿主只收严格可解码的文本（rejected 里是被拒的文件名）。label 按 existing 续号。
 *
 * 住在 helpers 里而不是 composer 组件内，是因为宿主也要用它（待发送消息的编辑
 * 弹窗要能加附件）——各写一份必然在编号规则/kind 判定上漂移，而漂移的后果是
 * 正文里的 `[pic_2]` 指向另一张图。
 */
async function attachmentsFromFiles(
  files: File[],
  existing: AgentInputAttachment[],
  options?: { uploads?: boolean; rejected?: string[] }
): Promise<AgentInputAttachment[]> {
  const created: AgentInputAttachment[] = []
  const pool = [...existing]
  for (const file of files) {
    const id = `att-${Date.now().toString(36)}-${Math.random()
      .toString(36)
      .slice(2, 8)}`
    if (file.type.startsWith("image/")) {
      const dataUrl = await readFileAsDataURL(file)
      if (!dataUrl) continue
      const att: AgentInputAttachment = {
        id,
        kind: "image",
        name: file.name || "image.png",
        mimeType: file.type || "image/png",
        dataUrl,
        size: file.size,
        label: nextAttachmentLabel("pic", pool),
        // 能上传的宿主里图片也传进会话的 downloads（智能体能读原图），data URL 只做预览。
        ...(options?.uploads ? { file, upload: { state: "queued" as const, loaded: 0, total: file.size } } : {}),
      }
      created.push(att)
      pool.push(att)
    } else if (options?.uploads) {
      const name = file.name || "file"
      const ext = name.includes(".")
        ? (name.split(".").pop() ?? "").toLowerCase()
        : undefined
      const att: AgentInputAttachment = {
        id,
        kind: "workspace",
        name,
        mimeType: file.type || "application/octet-stream",
        ext,
        size: file.size,
        fileCount: 1,
        totalBytes: file.size,
        label: nextAttachmentLabel("file", pool),
        file,
        upload: { state: "queued", loaded: 0, total: file.size },
      }
      created.push(att)
      pool.push(att)
    } else {
      const text = await readFileAsStrictText(file)
      if (text === null || text === "") {
        options?.rejected?.push(file.name || t(NS, "attachment.file"))
        continue
      }
      const ext = (file.name.split(".").pop() ?? "").toLowerCase()
      const att: AgentInputAttachment = {
        id,
        kind: "file",
        name: file.name || "file.txt",
        mimeType: file.type || "text/plain",
        text,
        ext,
        size: file.size,
        label: nextAttachmentLabel("file", pool),
      }
      created.push(att)
      pool.push(att)
    }
  }
  return created
}

export {
  useControllableString,
  optionText,
  optionPrefixText,
  optionFullText,
  formatTokens,
  readFileAsDataURL,
  readFileAsStrictText,
  formatAttachmentBytes,
  attachmentBlocksSend,
  nextAttachmentLabel,
  attachmentsFromFiles,
}
