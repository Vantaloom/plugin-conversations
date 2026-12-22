import assert from "node:assert/strict"
import test from "node:test"

import { focusHoldsPanel, InputModalityTracker } from "./input-modality"

test("键盘打开、焦点在面板里：指针移开不收，哪怕浏览器没把程序挪进来的焦点记成 focus-visible", () => {
  const tracker = new InputModalityTracker()
  tracker.noteKey()
  assert.equal(focusHoldsPanel(true, false, tracker.last), true)
})

test("鼠标点进面板（焦点在面板里但不是键盘焦点）：指针移开照常收", () => {
  const tracker = new InputModalityTracker()
  tracker.noteKey()
  tracker.notePointerDown()
  assert.equal(focusHoldsPanel(true, false, tracker.last), false)
})

test("焦点不在面板里：不挽留", () => {
  assert.equal(focusHoldsPanel(false, true, "keyboard"), false)
})

test("浏览器认的键盘焦点照样挽留", () => {
  assert.equal(focusHoldsPanel(true, true, "pointer"), true)
})
