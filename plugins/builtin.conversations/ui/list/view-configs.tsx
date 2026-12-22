// 会话、工程两块面板的「…」视图菜单配置（菜单本身是通用的 ViewMenu，见 plugins/sidebar/api.ts）。
// 选项前面一律是它自己的图标；状态类用带颜色的图标（不用实心圆点）。
// 当前尚未具备真实后端功能支撑的筛选项与属性可见性项统一置灰（disabled: true），真实可用的项可勾选。

import * as React from "react"
import {
  ArrowDownAZIcon,
  CalendarClockIcon,
  CircleAlertIcon,
  CircleDashedIcon,
  ClockArrowDownIcon,
  ClockArrowUpIcon,
  GitPullRequestIcon,
  GripVerticalIcon,
  LoaderCircleIcon,
  LoaderIcon,
  MessageSquareDotIcon,
  MessageSquareIcon,
  MonitorIcon,
  TagIcon,
  TimerIcon,
} from "lucide-react"

import { AgentsGlyph } from "@vantaloom/plugin-sdk/shared/sidebar-icons"
import { DEFAULT_ROW_APPEARANCE } from "../modules/conversation-list/extension-points"
import { type Machine, useMachines } from "@vantaloom/plugin-sdk/plugins/shell/api"
import { PR_STATUS_META, PrStatusIcon } from "@vantaloom/plugin-sdk/shared/pr-status"
import { CONVERSATIONS_VIEW_KEY, PROJECTS_VIEW_KEY, CONVERSATION_LIST_UI_STATE } from "./ui-state"
import type { FilterCategory, ViewConfig } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { MESSAGES } from "./i18n"

/** 「来源机器」：本机 + 工作组里的每台其他机器（离线的标出来）。两块面板共用；机器表随多机互联变，所以在渲染时拼。 */
const ORIGIN_KEY = "origin"
const TAGS_KEY = "tags"

function tagsFilter(tags: readonly string[]): FilterCategory {
  return {
    key: TAGS_KEY,
    label: MESSAGES.zh["field.tags"],
    icon: TagIcon,
    disabled: tags.length === 0,
    options: tags.map((tag) => ({
      value: tag,
      label: tag,
      leading: <TagIcon className="text-info-ink" />,
    })),
  }
}

function originFilter(machines: readonly Machine[]): FilterCategory {
  return {
    key: ORIGIN_KEY,
    label: MESSAGES.zh["field.machine"],
    icon: MonitorIcon,
    options: [
      {
        value: "local",
        label: MESSAGES.zh["machine.local"],
        leading: <MonitorIcon className="text-foreground/80" />,
      },
      ...machines
        .filter((machine) => !machine.isSelf)
        .map((machine) => ({
          value: machine.id,
          label: machine.name,
          offline: !machine.online,
          leading: <MonitorIcon className={machine.online ? "text-info-ink" : "text-muted-foreground/50"} />,
        })),
    ],
  }
}

/** 视图配置里的「来源机器」与「标签」换成当前实时工作组机器与会话已打标签集合。 */
export function useOriginFilter(config: ViewConfig, appliedTags?: readonly string[]): ViewConfig {
  const machines = useMachines()
  return React.useMemo(
    () => ({
      ...config,
      filterCategories: config.filterCategories.map((category) =>
        category.key === ORIGIN_KEY
          ? originFilter(machines)
          : category.key === TAGS_KEY
            ? tagsFilter(appliedTags ?? [])
            : category
      ),
    }),
    [appliedTags, config, machines]
  )
}

/* -------------------------------------------------------------------------- */
/* 会话                                                                         */
/* -------------------------------------------------------------------------- */

export const CONVERSATION_VIEW: ViewConfig = {
  state: { binding: CONVERSATION_LIST_UI_STATE, key: CONVERSATIONS_VIEW_KEY },
  showArchivedLabel: MESSAGES.zh["view.showArchived"],
  defaults: {
    sort: "recent",
    filters: {
      type: [],
      status: [],
      origin: [],
      tags: [],
      automation: [],
      pr: [],
      updated: [],
    },
    appearance: { ...DEFAULT_ROW_APPEARANCE },
    revealChildren: true,
    showArchived: false,
  },
  sortOptions: {
    recent: { label: MESSAGES.zh["sort.recentActive"], icon: ClockArrowDownIcon },
    oldest: { label: MESSAGES.zh["sort.oldestActive"], icon: ClockArrowUpIcon },
    title: { label: MESSAGES.zh["field.name"], icon: ArrowDownAZIcon },
    manual: { label: MESSAGES.zh["sort.manual"], icon: GripVerticalIcon },
  },
  filterCategories: [
    {
      key: "type",
      label: MESSAGES.zh["field.sessionType"],
      icon: MessageSquareIcon,
      disabled: true,
      options: [
        {
          value: "plain",
          label: MESSAGES.zh["type.regular"],
          disabled: true,
          leading: <MessageSquareIcon className="text-muted-foreground" />,
        },
        {
          value: "agent",
          label: MESSAGES.zh["type.customAgent"],
          disabled: true,
          leading: <AgentsGlyph className="text-info-ink" />,
        },
      ],
    },
    {
      key: "status",
      label: MESSAGES.zh["field.status"],
      icon: LoaderIcon,
      options: [
        {
          value: "running",
          label: MESSAGES.zh["status.running"],
          leading: <LoaderCircleIcon className="text-success-ink" />,
        },
        {
          value: "approval",
          label: MESSAGES.zh["status.pendingApproval"],
          leading: <CircleAlertIcon className="text-warning-ink" />,
        },
        {
          value: "unread",
          label: MESSAGES.zh["readState.unread"],
          disabled: true,
          leading: <MessageSquareDotIcon className="text-info-ink" />,
        },
        {
          value: "idle",
          label: MESSAGES.zh["status.idle"],
          leading: <CircleDashedIcon className="text-muted-foreground" />,
        },
      ],
    },
    originFilter([]),
    tagsFilter([]),
    {
      key: "automation",
      label: MESSAGES.zh["field.automation"],
      icon: TimerIcon,
      disabled: true,
      options: [
        {
          value: "auto",
          label: MESSAGES.zh["automation.createdBy"],
          disabled: true,
          leading: <TimerIcon className="text-warning-ink" />,
        },
        {
          value: "manual",
          label: MESSAGES.zh["automation.manual"],
          disabled: true,
          leading: <MessageSquareIcon className="text-muted-foreground" />,
        },
      ],
    },
    {
      key: "pr",
      label: MESSAGES.zh["field.review"],
      icon: GitPullRequestIcon,
      disabled: true,
      options: [
        {
          value: "open",
          label: PR_STATUS_META.open.label,
          disabled: true,
          leading: <PrStatusIcon status="open" className="size-4" />,
        },
        {
          value: "draft",
          label: PR_STATUS_META.draft.label,
          disabled: true,
          leading: <PrStatusIcon status="draft" className="size-4" />,
        },
        {
          value: "merged",
          label: PR_STATUS_META.merged.label,
          disabled: true,
          leading: <PrStatusIcon status="merged" className="size-4" />,
        },
        {
          value: "closed",
          label: PR_STATUS_META.closed.label,
          disabled: true,
          leading: <PrStatusIcon status="closed" className="size-4" />,
        },
        {
          value: "none",
          label: PR_STATUS_META.none.label,
          disabled: true,
          leading: <PrStatusIcon status="none" className="size-4" />,
        },
      ],
    },
    {
      key: "updated",
      label: MESSAGES.zh["field.lastActive"],
      icon: CalendarClockIcon,
      options: [
        MESSAGES.zh["time.today"],
        MESSAGES.zh["time.yesterday"],
        MESSAGES.zh["time.thisWeek"],
        MESSAGES.zh["time.earlier"],
      ].map((value) => ({
        value,
        label: value,
        leading: <CalendarClockIcon className="text-muted-foreground" />,
      })),
    },
  ],
  visibilityItems: [
    { key: "statusDot", label: MESSAGES.zh["prop.statusDot"] },
    { key: "badges", label: MESSAGES.zh["prop.badges"], disabled: true },
    { key: "pr", label: MESSAGES.zh["prop.prStatus"], disabled: true },
    { key: "machine", label: MESSAGES.zh["field.machine"] },
    { key: "lastActive", label: MESSAGES.zh["prop.lastActiveTime"] },
  ],
}

/* -------------------------------------------------------------------------- */
/* 工程                                                                         */
/* -------------------------------------------------------------------------- */

export const PROJECT_VIEW: ViewConfig = {
  state: { binding: CONVERSATION_LIST_UI_STATE, key: PROJECTS_VIEW_KEY },
  defaults: {
    sort: "recent",
    filters: { origin: [], status: [] },
    appearance: { ...DEFAULT_ROW_APPEARANCE, approvals: true },
    revealChildren: true,
  },
  sortOptions: {
    recent: { label: MESSAGES.zh["sort.recentActive"], icon: ClockArrowDownIcon },
    title: { label: MESSAGES.zh["field.name"], icon: ArrowDownAZIcon },
  },
  filterCategories: [
    originFilter([]),
    {
      key: "status",
      label: MESSAGES.zh["field.status"],
      icon: LoaderIcon,
      options: [
        {
          value: "approval",
          label: MESSAGES.zh["filter.hasPendingApproval"],
          leading: <CircleAlertIcon className="text-warning-ink" />,
        },
        {
          value: "running",
          label: MESSAGES.zh["filter.hasRunning"],
          leading: <LoaderCircleIcon className="text-success-ink" />,
        },
        {
          value: "unread",
          label: MESSAGES.zh["filter.hasUnread"],
          leading: <MessageSquareDotIcon className="text-info-ink" />,
        },
      ],
    },
  ],
  visibilityItems: [
    { key: "approvals", label: MESSAGES.zh["prop.approvalCount"] },
    { key: "machine", label: MESSAGES.zh["field.machine"] },
    { key: "statusDot", label: MESSAGES.zh["prop.sessionStatusDot"] },
    { key: "badges", label: MESSAGES.zh["prop.badges"], disabled: true },
    { key: "pr", label: MESSAGES.zh["prop.prStatus"], disabled: true },
    { key: "lastActive", label: MESSAGES.zh["prop.lastActiveTime"] },
  ],
}
