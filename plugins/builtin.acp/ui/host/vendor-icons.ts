// 厂商图标：有彩色的用彩色。只引图形那一个文件，从包的入口引会把整套 @lobehub/ui 带进来。

import ClaudeColor from "@lobehub/icons/es/Claude/components/Color"
import DeepSeekColor from "@lobehub/icons/es/DeepSeek/components/Color"
import GeminiColor from "@lobehub/icons/es/Gemini/components/Color"
import GeminiCLIColor from "@lobehub/icons/es/GeminiCLI/components/Color"
import KimiColor from "@lobehub/icons/es/Kimi/components/Color"
import MinimaxColor from "@lobehub/icons/es/Minimax/components/Color"
import MistralColor from "@lobehub/icons/es/Mistral/components/Color"
import QwenColor from "@lobehub/icons/es/Qwen/components/Color"
import ZhipuColor from "@lobehub/icons/es/Zhipu/components/Color"
import Cursor from "@lobehub/icons/es/Cursor/components/Mono"
import GithubCopilot from "@lobehub/icons/es/GithubCopilot/components/Mono"
import Grok from "@lobehub/icons/es/Grok/components/Mono"
import Ollama from "@lobehub/icons/es/Ollama/components/Mono"
import OpenAI from "@lobehub/icons/es/OpenAI/components/Mono"
import Windsurf from "@lobehub/icons/es/Windsurf/components/Mono"

import type { LobeBrandIconComp } from "./brand-icons"

export const VENDOR_ICONS: Record<string, LobeBrandIconComp> = {
  claude: ClaudeColor,
  openai: OpenAI,
  gemini: GeminiColor,
  "gemini-cli": GeminiCLIColor,
  deepseek: DeepSeekColor,
  qwen: QwenColor,
  kimi: KimiColor,
  zhipu: ZhipuColor,
  minimax: MinimaxColor,
  grok: Grok,
  mistral: MistralColor,
  ollama: Ollama,
  cursor: Cursor,
  windsurf: Windsurf,
  "github-copilot": GithubCopilot,
}
