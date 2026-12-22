// 工具行里的文件 / 文件夹名前面一个彩色图标（2026-12-01 用户：读取、探索、编辑这些行里有文件的地方都加，不然看着不清楚）。
// 和右侧「文件」卡片、文件标签同一套图标（shared/file-icons.tsx）；14px，跟行里的字一样高，放在链接里面（点图标也算点名字）。

import { FileTypeIcon, FolderTypeIcon } from "@vantaloom/plugin-sdk/shared/file-icons"

const ICON_CLASS = "mr-1 inline-block size-3.5 shrink-0 align-[-2px]"

export function FileLabel({ name, label, folder = false }: { name: string; label: string; folder?: boolean }) {
  return (
    <>
      {folder ? (
        <FolderTypeIcon name={name} className={ICON_CLASS} />
      ) : (
        <FileTypeIcon name={name} className={ICON_CLASS} />
      )}
      {label}
    </>
  )
}
