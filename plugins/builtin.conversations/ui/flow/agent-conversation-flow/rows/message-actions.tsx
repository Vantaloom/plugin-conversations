"use client"

import * as React from "react"

import { Button } from "@vantaloom/ui/components/button"
import { cn } from "@vantaloom/ui/lib/utils"

function AgentMessageActions({
  className,
  ...props
}: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="agent-message-actions"
      className={cn("flex items-center gap-1.5 text-muted-foreground", className)}
      {...props}
    />
  )
}

function AgentMessageAction({
  className,
  ...props
}: React.ComponentProps<typeof Button>) {
  return <Button size="icon-xs" variant="ghost" className={className} {...props} />
}

export { AgentMessageAction, AgentMessageActions }
