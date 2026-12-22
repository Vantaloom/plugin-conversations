// 工程（builtin.projects，与同名后端插件一对，L58）的公开面：Cordis 服务 `projects`。
// 侧栏的工程面板经这里拿工程列表；插件停用时 useProjectList() 给空的，工程里的会话回到会话面板。
// 会话属于哪个工程看会话记录上的 projectId（会话数据服务）；工程只带名称、模板、置顶与会话 id 的索引。

import * as React from "react"
import { useManagedPlugins, useWorkbench } from "@vantaloom/workbench-kernel"

import type { ProjectPatch, ProjectRecord, ProjectSessionsChoice } from "./contract"

export const PROJECTS_SERVICE = "projects"

export {
  EMPTY_TEMPLATE,
  type ProjectPatch,
  type ProjectRecord,
  type ProjectSessionsChoice,
  type ProjectTemplate,
} from "./contract"

export interface ProjectsService {
  /** 工程变了就通知（useSyncExternalStore 用）。 */
  subscribe(listener: () => void): () => void
  /** 全部工程（先建的在前）；没变时给同一个数组。后端插件没在跑时是空的。 */
  list(): readonly ProjectRecord[]
  get(id: string): ProjectRecord | undefined
  /** 新建一个工程（可选指定工程宿主机器）；失败抛错。 */
  create(title: string, hostMachine?: string): Promise<ProjectRecord>
  /** 改名 / 换模板 / 置顶（先在本地生效，失败退回并抛错）。 */
  update(id: string, patch: ProjectPatch): Promise<ProjectRecord>
  /**
   * 删工程。keep / keep-temporary：后端把会话移出工程、放进以工程命名的新文件夹（temporary 再标成临时会话）；
   * delete：先按手动删除同一条路逐个删工程里的会话（终端提示照常；有一个没删成就停下、工程保留），再删工程。
   * 结果：删掉了 true；中途停下（取消 / 失败，原因已提示）false。
   */
  remove(id: string, sessions: ProjectSessionsChoice): Promise<boolean>
}

declare module "cordis" {
  interface Context {
    projects: ProjectsService
  }
}

const NO_PROJECTS: readonly ProjectRecord[] = Object.freeze([])
const subscribeNothing = () => () => {}

/** 工程服务（插件停用时 undefined）；按 ctx 记住一份，插件启停后重取。 */
export function useProjectsService(): ProjectsService | undefined {
  const ctx = useWorkbench()
  const plugins = useManagedPlugins()
  return React.useMemo(
    () => ctx.get(PROJECTS_SERVICE) as ProjectsService | undefined,
    // plugins 只当版本号用：插件启停后重取一次。
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [ctx, plugins]
  )
}

/** 全部工程（插件停用时空）。 */
export function useProjectList(): readonly ProjectRecord[] {
  const service = useProjectsService()
  const subscribe = React.useCallback(
    (listener: () => void) => (service ? service.subscribe(listener) : subscribeNothing()),
    [service]
  )
  const get = React.useCallback(() => (service ? service.list() : NO_PROJECTS), [service])
  return React.useSyncExternalStore(subscribe, get, get)
}

/** 现存工程的 id（会话面板据此不列工程里的会话）。 */
export function useLiveProjectIds(): ReadonlySet<string> {
  const projects = useProjectList()
  return React.useMemo(() => new Set(projects.map((p) => p.id)), [projects])
}
