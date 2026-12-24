import * as React from "react"
import { useUiState, decodeStringList } from "@vantaloom/plugin-sdk/plugins/settings/api"

const expansion = { namespace: "builtin.conversations.expansion", backendOnly: true }
export function useExpansion(key: string) {
  const [items, write] = useUiState(expansion, key, decodeStringList)
  const set = React.useCallback<React.Dispatch<React.SetStateAction<ReadonlySet<string>>>>(next => {
    write(previous => [...(typeof next === "function" ? next(new Set(previous)) : next)])
  }, [write])
  return [React.useMemo(() => new Set(items), [items]), set] as const
}
