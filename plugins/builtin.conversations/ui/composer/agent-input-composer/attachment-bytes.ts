// 输入框附件的字节处理（纯函数，node 可测；helpers 转出）。

// 不能上传的宿主只收「确实是文本」的文件：严格 UTF-8 解码（非法字节直接判否，
// 而不是像 FileReader.readAsText 那样悄悄换成 U+FFFD），且不含 NUL。返回 null =
// 不是文本。这就是压缩包被改坏的那一步——readAsText 对二进制永远「成功」。
export function decodeStrictText(bytes: Uint8Array): string | null {
  try {
    const text = new TextDecoder("utf-8", { fatal: true }).decode(bytes)
    return text.includes("\u0000") ? null : text
  } catch {
    return null
  }
}

export async function readFileAsStrictText(
  file: Blob
): Promise<string | null> {
  try {
    return decodeStrictText(new Uint8Array(await file.arrayBuffer()))
  } catch {
    return null
  }
}

export function formatAttachmentBytes(n: number): string {
  if (n >= 1 << 30) return `${(n / (1 << 30)).toFixed(1)}GB`
  if (n >= 1 << 20) return `${(n / (1 << 20)).toFixed(1)}MB`
  if (n >= 1 << 10) return `${(n / (1 << 10)).toFixed(1)}KB`
  return `${n}B`
}
