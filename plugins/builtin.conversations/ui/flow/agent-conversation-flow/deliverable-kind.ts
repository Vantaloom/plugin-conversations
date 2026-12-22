// 交付物是不是图片 / 视频（按扩展名）：[[artifact:…]] 的声明类型纠正用。纯函数，单独成模块好核对。
// 交付物、文件引用、产物卡片上的图标一律用 @/shared/file-icons 的彩色文件图标（L68 13a），这里不再管图标。
//
// 判定只看地址的最后一段（去掉 ?query / #hash），大小写不敏感；认不出的扩展名不算图片也不算视频。

const IMAGE_EXTENSIONS = new Set(["png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "ico", "avif", "heic", "tif", "tiff", "psd"])
const VIDEO_EXTENSIONS = new Set(["mp4", "mov", "webm", "mkv", "avi", "m4v", "flv", "wmv"])

/** 地址最后一段的扩展名（小写；没有给 ""）。 */
function extensionOf(target: string): string {
  const noQuery = target.split(/[?#]/, 1)[0] ?? target
  const trimmed = noQuery.replace(/[\\/]+$/, "")
  const cut = Math.max(trimmed.lastIndexOf("/"), trimmed.lastIndexOf("\\"))
  const name = (cut >= 0 ? trimmed.slice(cut + 1) : trimmed).toLowerCase()
  const dot = name.lastIndexOf(".")
  return dot > 0 ? name.slice(dot + 1) : ""
}

/** 按扩展名：图片 / 视频；都不是给 undefined。data:image/… 是图片。 */
export function deliverableMediaKind(target: string): "image" | "video" | undefined {
  if (target.startsWith("data:image/")) return "image"
  const extension = extensionOf(target)
  if (IMAGE_EXTENSIONS.has(extension)) return "image"
  if (VIDEO_EXTENSIONS.has(extension)) return "video"
  return undefined
}

/**
 * 交付物声明类型的纠正：agent 写 `[[artifact:video .../x.gif]]` 时按扩展名
 * 改回 `image`。
 *
 * 为什么需要（实测）：提示词只说了「视频用 video、图片用 image」，**没有说
 * 判定依据是文件扩展名**。于是 agent 把 .gif 当成"会动的东西"标成 video，
 * 前端就真挂 `<video>` 播放器——GIF 塞进 video 解码失败，塌成一个文件 chip。
 * 实测一批 21 个 GIF 全部中招。
 *
 * 只纠正 image ↔ video 之间的错标：
 *  - `file` 本来就是兜底，无需纠正；
 *  - `service` 是 URL，没有扩展名可查；
 *  - 扩展名认不出来时**尊重 agent 的标注**（data: URL、无后缀、生僻后缀
 *    都不该被这里改判）。
 */
export function reconcileDeclaredArtifactType<T extends string>(
  declared: T,
  target: string
): T {
  if (declared !== "image" && declared !== "video") return declared
  const actual = deliverableMediaKind(target)
  return (actual ?? declared) as T
}
