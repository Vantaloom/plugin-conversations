import assert from "node:assert/strict"
import { test } from "node:test"

import { decodeStrictText, formatAttachmentBytes, readFileAsStrictText } from "./attachment-bytes.ts"

test("文本文件原样解出（含中文、换行、BOM 之后的内容）", () => {
  const text = "第一行\r\n第二行 émoji 🎉\n"
  assert.equal(decodeStrictText(new TextEncoder().encode(text)), text)
})

test("二进制一律判否：zip 头、非法 UTF-8、NUL 字节", () => {
  // zip 本地文件头 + 压缩数据里常见的高位字节
  const zip = new Uint8Array([0x50, 0x4b, 0x03, 0x04, 0x14, 0x00, 0x08, 0x00, 0x9c, 0xff])
  assert.equal(decodeStrictText(zip), null)
  assert.equal(decodeStrictText(new Uint8Array([0xc3, 0x28])), null)
  // 合法 UTF-8 但带 NUL（UTF-16 文本、很多二进制格式）：同样不是能当正文的文本
  assert.equal(decodeStrictText(new TextEncoder().encode("ab\u0000cd")), null)
})

test("readFileAsStrictText 走 Blob（浏览器 File 的父类）", async () => {
  assert.equal(await readFileAsStrictText(new Blob(["hello"])), "hello")
  assert.equal(await readFileAsStrictText(new Blob([new Uint8Array([0xff, 0xfe, 0x00])])), null)
})

test("大小格式", () => {
  assert.equal(formatAttachmentBytes(512), "512B")
  assert.equal(formatAttachmentBytes(2048), "2.0KB")
  assert.equal(formatAttachmentBytes(5 * 1024 * 1024), "5.0MB")
})
