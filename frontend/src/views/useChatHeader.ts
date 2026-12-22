// 对话页顶部状态词、输入区禁用与提示（从 ChatWorkspaceView 拆出，控制
// 行数；票 68 起，票 73 统一输入重写）：
// - 状态词与列表同一套（详情 conversation 块的驱动状态）；pending 权限优先
//   给“等待审批”；旧服务端缺块回退会话状态。
// - 能否发：有 conversation 块时按服务器的驱动/归属/在线（签名被阻、暂停、
//   模型切换在途也禁用）；旧服务端（无块）仍走旧 composerMode 判定。
// - 提示键：新服务端只有“没有可用助手/远程助手离线”；旧服务端保留 noHook。
// 纯函数，输入不被改动。
import { driverLabelKey } from '@/components/conversationModel'
import { stateLabelKey } from '@/components/chatWorkspaceModel'
import type { SessionDetail } from '@/api/schema'

export interface HeaderState {
  key: string | null
  className: string
}

export function headerStateOf(detail: SessionDetail | null, pendingPerms: number): HeaderState {
  if (detail === null) return { key: null, className: '' }
  if (pendingPerms > 0) return { key: 'sessions.chatAwaitingApproval', className: 'waiting' }
  const conv = detail.conversation
  if (conv !== null && conv !== undefined) {
    const state = conv.driver.state
    const className =
      state === 'local_waiting' ? 'waiting' : state === 'web_running' || state === 'local_running' ? 'running' : 'ended'
    return { key: driverLabelKey(state, conv.driver.agent_online), className }
  }
  return { key: stateLabelKey(detail.state), className: detail.state ?? '' }
}

// composerDisabledOf 工作台统一输入框的禁用条件（票 73 统一输入）：
// - 新服务端（有 conversation 块）：签名被阻、助手暂停、模型切换在途、
//   所属远程助手离线，或没有可用助手（agent_id 为空）。本机会话已结束不
//   禁用（服务端可自动续开），没装 hook 也不禁用（没本机行时走网页续开）。
// - 旧服务端（无块）：沿用旧 composerMode 判定与 ended 禁用；legacyMode
//   仅此分支使用（新服务端输入框不再按形态分叉）。
export function composerDisabledOf(
  detail: SessionDetail | null,
  signingBlocked: boolean,
  paused: boolean,
  switching: boolean,
  legacyMode: string = 'send',
  agentOnline: boolean = true,
): boolean {
  if (detail === null) return true
  const conv = detail.conversation
  if (conv !== null && conv !== undefined) {
    const noAgent = conv.agent_id === null || conv.agent_id === undefined || conv.agent_id === ''
    return signingBlocked || paused || switching || conv.driver.agent_online !== true || noAgent
  }
  const endedLocal = detail.state === 'ended' && detail.source !== 'agent' && legacyMode !== 'continue_web'
  const noInterject = legacyMode === 'interject' && detail.interject?.enabled !== true
  return signingBlocked || paused || switching || !agentOnline || endedLocal || legacyMode === 'none' || noInterject
}

// composerHintOf 发不了话时输入框上方一行小提示的文案键（空串不渲染）：
// - 新服务端：没有可用助手（agent_id 为空）→ chatConversation.noAgent；
//   所属远程助手离线 → chatConversation.stateOfflineNote。
// - 旧服务端：none → noAgent；interject 但没装 hook → chatInterject.noHook；
//   助手离线 → stateOfflineNote。agentOnline 由页面按代理快照给出。
export function composerHintOf(
  detail: SessionDetail | null,
  agentOnline: boolean,
  legacyMode: string = 'send',
): string {
  if (detail === null) return ''
  const conv = detail.conversation
  if (conv !== null && conv !== undefined) {
    if (conv.agent_id === null || conv.agent_id === undefined || conv.agent_id === '') return 'chatConversation.noAgent'
    if (conv.driver.agent_online !== true) return 'chatConversation.stateOfflineNote'
    return ''
  }
  if (legacyMode === 'none') return 'chatConversation.noAgent'
  if (legacyMode === 'interject' && detail.interject?.enabled !== true) return 'chatInterject.noHook'
  if (!agentOnline) return 'chatConversation.stateOfflineNote'
  return ''
}
