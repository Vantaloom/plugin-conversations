import type { ComposerOptions } from "./api"

/** The old mount effect could write auto without a menu pick. Keep other saved choices. */
export function restoredPermissionMode(options: ComposerOptions | undefined, applied?: string): string {
  const picked = options?.permissionModeId?.trim()
  if (picked && (options?.permissionModePicked || picked !== "auto")) return picked
  return applied?.trim() || picked || ""
}
