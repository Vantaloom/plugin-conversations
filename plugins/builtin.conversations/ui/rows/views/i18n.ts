export const NS = "flow-rows-views"

export const MESSAGES = {
  zh: {
    "label.interactiveView": "交互视图",
    "view.incomplete": "」没有生成完整，这次没有可交互的内容。",
    "view.scriptError": "视图脚本出错",
    "view.scriptErrorPrefix": "脚本出错 ·",
    "view.rerun": "重新运行",
    "view.noDetails": "（没有说明）",
    "view.generating": "正在生成{title}",
    "report.title": "汇报",
    "report.cardTitle": "汇报卡片",
    "report.truncated": "内容超过渲染上限，已截断展示。",
  },
  en: {
    "label.interactiveView": "Interactive view",
    "view.incomplete": "\" did not finish generating; no interactive content available.",
    "view.scriptError": "View script error",
    "view.scriptErrorPrefix": "Script error ·",
    "view.rerun": "Rerun",
    "view.noDetails": "(no details)",
    "view.generating": "Generating {title}",
    "report.title": "Brief",
    "report.cardTitle": "Brief card",
    "report.truncated": "Content exceeded the render limit and was truncated.",
  },
} as const
