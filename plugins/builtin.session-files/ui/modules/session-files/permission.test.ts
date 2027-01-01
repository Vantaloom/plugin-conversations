import assert from "node:assert/strict"
import test from "node:test"

import { restoredPermissionMode } from "./permission"

test("refresh keeps the applied mode through draft loading and legacy mount defaults", () => {
  for (const mode of ["unrestricted", "acceptEdits"]) {
    assert.equal(restoredPermissionMode(undefined, mode), mode)
    assert.equal(restoredPermissionMode({}, mode), mode)
    assert.equal(restoredPermissionMode({ permissionModeId: "auto" }, mode), mode)
    assert.equal(restoredPermissionMode({ permissionModeId: "auto", permissionModePicked: true }, mode), "auto")
    assert.equal(restoredPermissionMode({ permissionModeId: "acceptEdits" }, mode), "acceptEdits")
  }
  assert.equal(restoredPermissionMode({ permissionModeId: "unrestricted" }), "unrestricted")
  assert.equal(restoredPermissionMode({}), "")
})
