// 看进展（票 65）的目标远程助手纯判定：与分叉/接管目标（pickForkAgent）
// 同一把尺子，但不要求远程助手在线——离线也能建跟随行，恢复在线后自动
// 补齐。组件只渲染结果，不掺判定分支；输入数组与对象不被改动（不可变
// 约定）。
import type { AgentProxy } from '@/api/schema'
import { pathInSubtree } from '@/components/chatWorkspaceModel'
import type { ForkTargetState } from '@/components/chatWorkspaceModel'

// FollowTarget 是看进展目标：ready 时 agentId 非空，online 表示这台远程
// 助手当前是否在线（离线仍 ready，界面给离线提示而不禁用）；其余状态与
// 接管同义（notAllowed=唯一助手不覆盖目录；ambiguous=多助手命中不了；
// offline=一个助手都没有）。
export interface FollowTarget {
  state: ForkTargetState
  agentId: string
  online: boolean
}

// pickFollowAgent 从远程助手列表与会话目录选看进展目标：按允许的文件夹
// 子树命中恰一个 → ready（带在线标记）；无命中且只有一个助手 → notAllowed
// （cwd 空交给服务器校验，维持 ready）；多助手命中不了（或命中多个）→
// ambiguous；没有助手 → offline。输入数组不被改动。
export function pickFollowAgent(proxies: readonly AgentProxy[], cwd: string): FollowTarget {
  if (proxies.length === 0) return { state: 'offline', agentId: '', online: false }
  const matched =
    cwd === ''
      ? []
      : proxies.filter((proxy) => (proxy.folders ?? []).some((folder) => pathInSubtree(cwd, folder)))
  if (matched.length === 1) {
    const only = matched[0]!
    return { state: 'ready', agentId: only.agent_id, online: only.online === true }
  }
  if (matched.length === 0 && proxies.length === 1) {
    const only = proxies[0]!
    if (cwd !== '') return { state: 'notAllowed', agentId: '', online: false }
    return { state: 'ready', agentId: only.agent_id, online: only.online === true }
  }
  return { state: 'ambiguous', agentId: '', online: false }
}