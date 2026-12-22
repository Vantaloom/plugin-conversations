// Conversations and the agent host: nine of the package's plugins share this program.
package main

import (
	"vantaloom.dev/plugins/conversations/agents"
	"vantaloom.dev/plugins/conversations/artifacts"
	"vantaloom.dev/plugins/conversations/conversations"
	"vantaloom.dev/plugins/conversations/harness"
	"vantaloom.dev/plugins/conversations/orchestration"
	"vantaloom.dev/plugins/conversations/projects"
	"vantaloom.dev/plugins/conversations/sessionfiles"
	"vantaloom.dev/plugins/conversations/taskmode"
	"vantaloom.dev/plugins/conversations/temporary"
	"vantaloom.dev/sdk/go/plugin"
)

func main() {
	plugin.RunSuite(map[string]plugin.MountFunc{
		"builtin.conversations":           conversations.Mount,
		"builtin.acp":                     agents.Mount,
		"core.harness":                    harness.Mount,
		"core.orchestration":              orchestration.Mount,
		"builtin.session-files":           sessionfiles.Mount,
		"builtin.projects":                projects.Mount,
		"builtin.task-mode":               taskmode.Mount,
		"builtin.artifacts":               artifacts.Mount,
		"builtin.temporary-conversations": temporary.Mount,
	})
}
