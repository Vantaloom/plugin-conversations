// 标签页区收起时，从对话顶栏再打开（标签条上的收起按钮跟着标签页区一起不见了）。

import { PanelRightOpenIcon } from "lucide-react"
import { useTabsLayout, useWorkbench } from "@vantaloom/workbench-kernel"

import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { PaneIconButton } from "@vantaloom/plugin-sdk/shared/pane-icon-button"

import { NS } from "./i18n"

export function OpenTabsPaneButton() {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const layout = useTabsLayout()
  // 并排着（或铺满）时不用它：标签条上有收起按钮。并排放不下自动收起时它也在，点开 = 叠在对话上临时看
  // （data-peek-anchor：指针从浮层移回这个按钮不算移走）。
  if (layout.open && (layout.maximized || layout.fits)) return null
  return (
    <PaneIconButton
      label={_t("action.openTabs")}
      data-peek-anchor="tabs"
      className="vtl-chip-in"
      onClick={() => ctx.tabs.setPaneOpen(true)}
    >
      <PanelRightOpenIcon />
    </PaneIconButton>
  )
}
