import assert from "node:assert/strict"
import { describe, it } from "node:test"

import { composerAttachmentsOf } from "./restored-attachments"

// 回退：被回退的消息连同附件回到输入框，正文里的 [pic_1] / [file_1] 有对应的附件、不用重传。
describe("composerAttachmentsOf", () => {
  it("turns the message's downloads back into composer attachments under the same labels", () => {
    const got = composerAttachmentsOf(
      [
        { kind: "image", name: "shot.png", mimeType: "image/png", label: "pic_1", path: "D:\\data\\sessions\\c1\\scratchpad\\downloads\\shot-1.png", totalBytes: 2048, width: 640, height: 480 },
        { kind: "file", name: "notes.TXT", mimeType: "text/plain", label: "file_1", path: "/data/sessions/c1/scratchpad/downloads/notes.txt", totalBytes: 12 },
      ],
      1000
    )
    assert.equal(got.length, 2)
    assert.deepEqual(got[0], {
      id: "restored-rs-0",
      kind: "image",
      name: "shot.png",
      mimeType: "image/png",
      size: 2048,
      label: "pic_1",
      downloadName: "shot-1.png",
      path: "D:\\data\\sessions\\c1\\scratchpad\\downloads\\shot-1.png",
      width: 640,
      height: 480,
    })
    assert.equal(got[1]!.kind, "workspace")
    assert.equal(got[1]!.label, "file_1")
    assert.equal(got[1]!.downloadName, "notes.txt")
    assert.equal(got[1]!.ext, "txt")
    assert.equal(got[1]!.upload, undefined)
  })

  it("skips what is not a file in the conversation's downloads", () => {
    assert.deepEqual(composerAttachmentsOf([{ kind: "card", name: "a card" }]), [])
    assert.deepEqual(composerAttachmentsOf(undefined), [])
  })
})
