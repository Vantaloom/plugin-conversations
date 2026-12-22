// 交付物是不是图片 / 视频的判定与声明类型纠正（GIF 被标成 video）。

import assert from "node:assert/strict"
import { test } from "node:test"

import {
  deliverableMediaKind,
  reconcileDeclaredArtifactType,
} from "./deliverable-kind"

test("按扩展名判断图片 / 视频，大小写不敏感，query / hash 不算", () => {
  assert.equal(deliverableMediaKind("/tmp/a.PNG"), "image")
  assert.equal(deliverableMediaKind("D:\\out\\chart.svg"), "image")
  assert.equal(deliverableMediaKind("/tmp/clip.mp4?x=1#t"), "video")
  assert.equal(deliverableMediaKind("data:image/png;base64,AAAA"), "image")
  assert.equal(deliverableMediaKind("/tmp/report.pdf"), undefined)
  assert.equal(deliverableMediaKind("D:\\v1.2\\notes"), undefined)
  assert.equal(deliverableMediaKind("D:/out/build/"), undefined)
})

test(".gif 标成 video 会被纠正成 image（本次的核心 bug）", () => {
  assert.equal(
    reconcileDeclaredArtifactType("video", "machine://local/x/preview/01-orbit.gif"),
    "image"
  )
})

test("其他图片格式同样纠正", () => {
  for (const ext of ["gif", "png", "jpg", "jpeg", "webp", "svg", "bmp", "ico", "avif"]) {
    assert.equal(
      reconcileDeclaredArtifactType("video", `machine://local/a/b.${ext}`),
      "image",
      `.${ext} 应纠正为 image`
    )
  }
})

test("真视频标成 image 也会被纠正回来", () => {
  for (const ext of ["mp4", "webm", "mov", "mkv", "m4v"]) {
    assert.equal(
      reconcileDeclaredArtifactType("image", `machine://local/a/b.${ext}`),
      "video",
      `.${ext} 应纠正为 video`
    )
  }
})

test("标对了就原样放行", () => {
  assert.equal(reconcileDeclaredArtifactType("video", "a/x.mp4"), "video")
  assert.equal(reconcileDeclaredArtifactType("image", "a/x.gif"), "image")
})

test("file 与 service 不参与纠正（无从校验，也不该猜）", () => {
  assert.equal(reconcileDeclaredArtifactType("file", "a/x.gif"), "file")
  assert.equal(reconcileDeclaredArtifactType("file", "a/x.mp4"), "file")
  assert.equal(reconcileDeclaredArtifactType("service", "http://127.0.0.1:3000"), "service")
  // service 即使地址带 .gif 也不改判：它是服务地址，语义不是文件。
  assert.equal(reconcileDeclaredArtifactType("service", "http://x/y.gif"), "service")
})

test("扩展名认不出来时尊重 agent 的标注", () => {
  // data: URL 没有扩展名。
  assert.equal(
    reconcileDeclaredArtifactType("video", "data:video/mp4;base64,AAAA"),
    "video"
  )
  // 无后缀。
  assert.equal(reconcileDeclaredArtifactType("image", "machine://local/a/rawfile"), "image")
  // 生僻 / 非媒体后缀：不是图片也不是视频，这里不改判。
  assert.equal(reconcileDeclaredArtifactType("video", "machine://local/a/x.zip"), "video")
  assert.equal(reconcileDeclaredArtifactType("image", "machine://local/a/x.md"), "image")
})

test("查询串与 hash 不影响判定", () => {
  assert.equal(
    reconcileDeclaredArtifactType("video", "machine://local/a/x.gif?v=2"),
    "image"
  )
  assert.equal(
    reconcileDeclaredArtifactType("video", "machine://local/a/x.gif#frag"),
    "image"
  )
})

test("大小写不敏感", () => {
  assert.equal(reconcileDeclaredArtifactType("video", "a/X.GIF"), "image")
  assert.equal(reconcileDeclaredArtifactType("video", "a/X.Gif"), "image")
})

test("deliverableMediaKind 本身：gif 是 image，mp4 是 video（纠正的判据来源）", () => {
  assert.equal(deliverableMediaKind("a/x.gif"), "image")
  assert.equal(deliverableMediaKind("a/x.mp4"), "video")
})
