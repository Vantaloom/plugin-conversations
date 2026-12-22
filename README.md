# Conversations

Conversations with agents: storage, the list, the flow, the composer and the host that runs agents. One package, fifteen plugins. The agents themselves are plugins of their own.

| Directory | |
| --- | --- |
| `conversations/` | `builtin.conversations`: conversations and their events. |
| `agents/` | `builtin.acp`: runs agents over ACP, whatever their vendor. |
| `vtl/` | The `vtl` command agents find on their PATH. |
| `harness/` | `core.harness`: collects the tools of all plugins and hands them to agents. |
| `orchestration/` | `core.orchestration`: conversations hand work to each other. |
| `sessionfiles/` | `builtin.session-files`: attachments, drafts and the file history behind rollbacks. |
| `projects/` `taskmode/` `artifacts/` `temporary/` | Projects, task mode, delivered files and conversations that clean themselves up. |
| `main.go` | Puts these nine into one program, each still runs in a process of its own. |
| `plugins/<plugin id>/` | Manifest and interface of each plugin. Trace, inbox, timeline, avatars, mascot and syntax highlighting are interfaces only. |
| `plugins/<plugin id>/ui/modules/` | What other plugins may import. Exports are only ever added. |

- Local development expects the main repository checked out at `../../Vantaloom-ui`: the Go SDK, the generated protocol code and the interface SDK come from there.
- `npm ci` once, for the packages the interface bundles.
- Built and released across 6 platforms (`linux/darwin/windows × amd64/arm64`) by the shared release workflow (`release-plugin.yml` on the `plugin-sdk` branch of `Vantaloom/Vantaloom-plugins`).
