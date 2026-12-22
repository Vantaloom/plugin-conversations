// 回复里的文件引用怎么认（L68 第 10、17 条）：各平台的路径形态认得出，版本号、网址、日期这类不当文件。

import assert from "node:assert/strict"
import test from "node:test"

import { type FileRef, fileRefDisplay, fileRefLinkLabel, fileRefName, findFileRefs, isAbsoluteFileRef, parseFileRefTarget } from "./file-refs"

/** 正文里认出来的引用：[原文, 路径, 行号?]。 */
const refs = (text: string) =>
  findFileRefs(text).map((m) => [text.slice(m.start, m.end), m.ref.path, ...(m.ref.line ? [m.ref.line] : []), ...(m.ref.column ? [m.ref.column] : [])])

test("正文：Windows 绝对路径（反斜杠、正斜杠）", () => {
  assert.deepEqual(refs("改了 D:\\Projects\\app\\main.go 和 C:/Users/me/notes.md 两处"), [
    ["D:\\Projects\\app\\main.go", "D:\\Projects\\app\\main.go"],
    ["C:/Users/me/notes.md", "C:/Users/me/notes.md"],
  ])
  // 两层以上的文件夹也算；只有一层、又没有扩展名的不算（多半是带空格的路径被切断了）。
  assert.deepEqual(refs("仓库在 D:\\Projects\\Vantaloom-ui 下"), [["D:\\Projects\\Vantaloom-ui", "D:\\Projects\\Vantaloom-ui"]])
  assert.deepEqual(refs("在 D:\\My Docs\\a.txt"), [])
})

test("正文：POSIX 绝对路径、~ 路径", () => {
  assert.deepEqual(refs("see /home/user/app/main.py and ~/.codex/config.toml"), [
    ["/home/user/app/main.py", "/home/user/app/main.py"],
    ["~/.codex/config.toml", "~/.codex/config.toml"],
  ])
  assert.deepEqual(refs("输出在 /tmp/build/out。"), [["/tmp/build/out", "/tmp/build/out"]])
  // 认得的扩展名结尾的，不管从哪个根开始。
  assert.deepEqual(refs("见 /srv2/x/report.pdf"), [["/srv2/x/report.pdf", "/srv2/x/report.pdf"]])
  // Windows 上的 MSYS 单字母盘符与 $CODEX_HOME 引用（L88）。
  assert.deepEqual(refs("路径 /d/Projects/Vantaloom-ui 和 $CODEX_HOME/generated_images/cat.png"), [
    ["/d/Projects/Vantaloom-ui", "/d/Projects/Vantaloom-ui"],
    ["$CODEX_HOME/generated_images/cat.png", "$CODEX_HOME/generated_images/cat.png"],
  ])
})

test("正文：带扩展名的相对路径、认得的文件名、行号后缀", () => {
  assert.deepEqual(refs("先看 src/app.ts:12，再看 lib\\util.rs:3:7 和 README.md"), [
    ["src/app.ts:12", "src/app.ts", 12],
    ["lib\\util.rs:3:7", "lib\\util.rs", 3, 7],
    ["README.md", "README.md"],
  ])
  assert.deepEqual(refs("改了 ./scripts/build.sh、../docs/a.md#L40 与 Makefile"), [
    ["./scripts/build.sh", "./scripts/build.sh"],
    ["../docs/a.md#L40", "../docs/a.md", 40],
    ["Makefile", "Makefile"],
  ])
  assert.deepEqual(refs("范围 a/b.go:10-20 只跳第一行"), [["a/b.go:10-20", "a/b.go", 10]])
  assert.deepEqual(refs("配置写进 .env 和 .env.local"), [
    [".env", ".env"],
    [".env.local", ".env.local"],
  ])
})

test("正文：句末标点、括号、引号、中文、@ 不算进路径", () => {
  assert.deepEqual(refs("（见 src/a.ts）。"), [["src/a.ts", "src/a.ts"]])
  assert.deepEqual(refs("文件是src/a.ts，已改"), [["src/a.ts", "src/a.ts"]])
  assert.deepEqual(refs("\"package.json\" 里"), [["package.json", "package.json"]])
  assert.deepEqual(refs("看 @src/a.ts."), [["src/a.ts", "src/a.ts"]])
  assert.deepEqual(refs("注意:src/a.ts"), [["src/a.ts", "src/a.ts"]])
})

test("正文：file:// 地址解码成路径", () => {
  assert.deepEqual(refs("打开 file:///D:/out/report%20v2.html 看"), [["file:///D:/out/report%20v2.html", "D:/out/report v2.html"]])
  assert.deepEqual(refs("file:///home/me/a.txt"), [["file:///home/me/a.txt", "/home/me/a.txt"]])
})

test("正文的误判：版本号、日期、分数、网址、域名、库名、缩写、时间", () => {
  for (const text of [
    "升级到 v1.2.3 或 1.0",
    "日期 2026/12/16 和 12/16",
    "一半是 1/2，and/or，TCP/IP",
    "文档在 https://example.com/docs/a.html 里",
    "访问 example.com 或 vantaloom.dev",
    "仓库 github.com/vantaloom/app/main.go",
    "用 Node.js 和 Next.js 写",
    "e.g. 这个，i.e. 那个",
    "12:30 开会",
    "接口 /api/v1/users 返回",
    "所有 .ts 文件、*.md 都改",
    "分支 origin/main",
    "localhost:3000/api",
  ]) {
    assert.deepEqual(refs(text), [], text)
  }
})

const target = (raw: string, mode: "code" | "link"): FileRef | null => parseFileRefTarget(raw, mode)

test("反引号：整段是路径才算；绝对路径里可以有空格与中文；文件夹要以分隔符结尾", () => {
  assert.deepEqual(target("src/a.ts", "code"), { path: "src/a.ts" })
  assert.deepEqual(target("D:\\My Docs\\报告.docx", "code"), { path: "D:\\My Docs\\报告.docx" })
  assert.deepEqual(target("apps/workbench/", "code"), { path: "apps/workbench/", folder: true })
  assert.deepEqual(target("package.json", "code"), { path: "package.json" })
  assert.deepEqual(target("main.go:42", "code"), { path: "main.go", line: 42 })
  assert.deepEqual(target("/tmp", "code"), { path: "/tmp" })
  for (const raw of ["npm run build", "origin/main", "feature/x", "a.b", "this.props", "useState()", "https://a.com/x.html", "import a from b.js", "/api/users", "*.ts"]) {
    assert.equal(target(raw, "code"), null, raw)
  }
})

test("链接目标：网址、锚点、别的协议不算；其余都算（含百分号编码、#L 行号）", () => {
  assert.deepEqual(target("docs/spec%20v2.md#L12", "link"), { path: "docs/spec v2.md", line: 12 })
  assert.deepEqual(target("file:///C:/a/b.txt", "link"), { path: "C:/a/b.txt" })
  assert.deepEqual(target("notes", "link"), { path: "notes" })
  assert.deepEqual(target("/api/whatever", "link"), { path: "/api/whatever" })
  for (const raw of ["https://a.com/a.md", "mailto:a@b.c", "#section", "vscode://file/a", ""]) {
    assert.equal(target(raw, "link"), null, raw)
  }
})

test("显示名与绝对路径判断", () => {
  assert.equal(fileRefName({ path: "D:\\a\\b\\c.ts" }), "c.ts")
  assert.equal(fileRefName({ path: "apps/workbench/", folder: true }), "workbench")
  assert.equal(isAbsoluteFileRef({ path: "D:/a" }), true)
  assert.equal(isAbsoluteFileRef({ path: "~/a" }), true)
  assert.equal(isAbsoluteFileRef({ path: "/a" }), true)
  assert.equal(isAbsoluteFileRef({ path: "a/b.ts" }), false)
})

// 12-16 用户定：文件引用只显示文件名（带行号就带上），完整路径在提示里。
test("文件引用只显示文件名，带行号的跟上行号；链接里作者写的路径也只显示文件名", () => {
  assert.equal(fileRefDisplay({ path: "C:\\Users\\me\\proj\\notes.md" }), "notes.md")
  assert.equal(fileRefDisplay({ path: "/home/me/proj/src/main.go", line: 5, column: 2 }), "main.go:5")
  assert.equal(fileRefDisplay({ path: "src/components/", folder: true }), "components")
  const ref: FileRef = { path: "D:/a/b/report.pdf" }
  assert.equal(fileRefLinkLabel("季度报告", ref), "季度报告")
  assert.equal(fileRefLinkLabel("D:/a/b/report.pdf", ref), "report.pdf")
  assert.equal(fileRefLinkLabel("  ", ref), "report.pdf")
})
