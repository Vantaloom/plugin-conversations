export const NS = "agent-processes"

export const MESSAGES = {
  zh: {
    "chip.label": "后台命令",
    "chip.hint": "智能体起的后台命令",
    "panel.title": "后台命令",
    "panel.close": "收起",
    "action.stop": "结束",
    "status.running": "运行中",
    "status.stopped": "已结束",
    "status.exited": "已退出",
    "status.failed": "退出码 {code}",
    "status.failedNoCode": "失败",
    "tab.kind": "后台命令",
    "tab.copyCommand": "复制命令",
    "tab.copied": "已复制",
  },
  en: {
    "chip.label": "Background",
    "chip.hint": "Background commands started by the agent",
    "panel.title": "Background commands",
    "panel.close": "Collapse",
    "action.stop": "Stop",
    "status.running": "Running",
    "status.stopped": "Stopped",
    "status.exited": "Exited",
    "status.failed": "Exit code {code}",
    "status.failedNoCode": "Failed",
    "tab.kind": "Background command",
    "tab.copyCommand": "Copy command",
    "tab.copied": "Copied",
  },
} as const
