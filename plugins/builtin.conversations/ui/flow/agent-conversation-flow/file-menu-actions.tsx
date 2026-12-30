import * as React from "react"
import { Slot } from "@vantaloom/workbench-kernel"
import { CONVERSATION_SLOTS, type ConversationFileMenuContext } from "../../modules/conversation/extension-points"
import { FlowLocationContext } from "./flow-location"

export function FileMenuActions({ path, machineId }: { path?: string; machineId?: string }) {
  const location = React.useContext(FlowLocationContext)
  if (!location || !path) return null
  return (
    <Slot<ConversationFileMenuContext>
      id={CONVERSATION_SLOTS.fileMenu}
      context={{ conversationId: location.conversationId, path, machineId }}
    />
  )
}
