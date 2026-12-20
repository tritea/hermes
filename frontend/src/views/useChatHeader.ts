// 对话页顶部状态词（从 ChatWorkspaceView 拆出，控制行数；票 68）：与列表
// 同一套状态词（详情 conversation 块的驱动状态）；pending 权限优先给
// “等待审批”；旧服务端缺块回退会话状态。纯函数，输入不被改动。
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
      state === 'local_waiting' ? 'waiting' : state === 'local_running' || state === 'web_running' ? 'running' : 'ended'
    return { key: driverLabelKey(state, conv.driver.agent_online), className }
  }
  return { key: stateLabelKey(detail.state), className: detail.state ?? '' }
}

// composerDisabledOf 工作台 composer 的禁用条件（与 ChatComposerNotes 的
// 提示一一对应）：签名被阻、助手暂停、模型切换在途、对话所属远程助手离线
// （票 68），或本机会话已结束（票 48 A 的 ended 禁用语义）。
export function composerDisabledOf(
  detail: SessionDetail | null,
  signingBlocked: boolean,
  paused: boolean,
  switching: boolean,
  mode: string = 'send',
): boolean {
  if (detail === null) return true
  const conv = detail.conversation
  // 旧服务端缺 conversation 块时没有 agent_online：不因离线禁用（旧行为）。
  const online = conv !== null && conv !== undefined ? conv.driver.agent_online === true : true
  // continue_web（在网页上继续）正是要给本机已结束的对话发第一句话起进程，
  // 不因本机 ended 禁用；其余形态维持旧有的本机 ended 禁用。
  const endedLocal = detail.state === 'ended' && detail.source !== 'agent' && mode !== 'continue_web'
  return signingBlocked || paused || switching || !online || endedLocal
}