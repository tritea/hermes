// 对话工作台的轮次信号匹配（决策 15 的纯判定，票 67 扩展挂点）：从
// ChatWorkspaceView 拆出——视图只留事件循环，匹配规则在这里收口（可单测，
// 行为由 ChatWorkspaceViewRealtime/ChatWorkspaceViewHook 的工作台级用例钉住）。
// 纯函数：输入事件与上下文不被改动（不可变约定）。
import { requestSummarySchema, sessionSummarySchema, StreamEventType } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'
import { rejectionOf } from '@/components/agentRejections'

// TurnSignalContext 是匹配所需的取值：rowIDs 是这条对话的成员行 ID 集合
// （票 68：事件带的是成员行 ID，页面按集合匹配）；interjectNotice 是插话
// 侧的扩展匹配（票 67：值守挂起提醒挂在本机行上——notice.created 命中
// interject.local_session_id、notice.updated 命中 hold_notice_id，跟随行
// 页的行 ID 对不上，由 useChatInterject 提供）。
export interface TurnSignalContext {
  rowIDs: ReadonlySet<string>
  interjectNotice: (ev: StreamEvent) => boolean
}

// isTurnFinishedNotice 一轮结束提醒（票 09）：载荷 kind=turn_finished。
export function isTurnFinishedNotice(ev: StreamEvent): boolean {
  if (ev.type !== StreamEventType.NoticeCreated) return false
  if (ev.payload === null || typeof ev.payload !== 'object') return false
  return (ev.payload as Record<string, unknown>).kind === 'turn_finished'
}

// sessionUpdatedRowIDOf 宽松解析一条 session.updated 里的会话行 ID：
// ref_id 是行 ID；载荷是会话摘要视图（含 id），两者都认。
export function sessionUpdatedRowIDOf(ev: StreamEvent): string {
  if (ev.type !== StreamEventType.SessionUpdated) return ''
  if (typeof ev.ref_id === 'string' && ev.ref_id !== '') return ev.ref_id
  const parsed = sessionSummarySchema.safeParse(ev.payload)
  return parsed.success ? parsed.data.id : ''
}

// isListTurnSignal 列表态（/chat）下值得重拉侧栏的轮次信号。票 68：
// hook 上报建出/更新会话时服务端发 session.updated，列表也要静默重拉。
export function isListTurnSignal(ev: StreamEvent): boolean {
  return (
    ev.type === StreamEventType.AgentMessage ||
    ev.type === StreamEventType.SessionUpdated ||
    isTurnFinishedNotice(ev)
  )
}

// endedRowIDOf 宽松解析一条 agent.session_ended 载荷里的会话行 ID（票 35）。
function endedRowIDOf(payload: unknown): string {
  if (payload === null || typeof payload !== 'object') return ''
  const v = (payload as Record<string, unknown>).claude_session_id
  return typeof v === 'string' ? v : ''
}

// noticeSessionIDOf 宽松解析提醒载荷里的 session.id（票 68：提醒按成员行
// 集合匹配）。
function noticeSessionIDOf(payload: unknown): string {
  if (payload === null || typeof payload !== 'object') return ''
  const session = (payload as Record<string, unknown>).session
  if (session === null || typeof session !== 'object') return ''
  const id = (session as Record<string, unknown>).id
  return typeof id === 'string' ? id : ''
}

// touchesCurrentSession 选出“本对话有进展”的事件（决策 15，票 68 改为
// 按成员行集合匹配）：成员行的 agent.message、session.updated（hook 上报
// 建出/状态变化，详情与成员行集合据此刷新）、指向成员的 notice.created/
// updated、request.created/updated、agent.session_rejected /
// agent.message_rejected / agent.session_ended（票 27/35）。票 67：挂起
// 提醒挂在本机行上——notice.created 命中 interject.local_session_id、
// notice.updated 命中 hold_notice_id 同样算（跟随行页靠这两条撑起横幅）。
export function touchesCurrentSession(ev: StreamEvent, ctx: TurnSignalContext): boolean {
  if (ctx.rowIDs.size === 0) return false
  if (ev.type === StreamEventType.AgentMessage) return ctx.rowIDs.has(ev.ref_id)
  if (ev.type === StreamEventType.SessionUpdated) {
    const rowID = sessionUpdatedRowIDOf(ev)
    return rowID !== '' && ctx.rowIDs.has(rowID)
  }
  if (ev.type === StreamEventType.NoticeUpdated) {
    return ctx.rowIDs.has(noticeSessionIDOf(ev.payload)) || ctx.interjectNotice(ev)
  }
  if (ev.type === StreamEventType.NoticeCreated) {
    return ctx.rowIDs.has(noticeSessionIDOf(ev.payload)) || ctx.interjectNotice(ev)
  }
  if (ev.type === StreamEventType.RequestCreated || ev.type === StreamEventType.RequestUpdated) {
    const parsed = requestSummarySchema.safeParse(ev.payload)
    return parsed.success && ctx.rowIDs.has(parsed.data.session.id)
  }
  if (ev.type === StreamEventType.AgentSessionRejected || ev.type === StreamEventType.AgentMessageRejected) {
    const rejection = rejectionOf(ev.payload)
    return rejection !== null && ctx.rowIDs.has(rejection.sessionID)
  }
  if (ev.type === StreamEventType.AgentSessionEnded) {
    return ctx.rowIDs.has(ev.ref_id) || ctx.rowIDs.has(endedRowIDOf(ev.payload))
  }
  return false
}
