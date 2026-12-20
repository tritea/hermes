// 对话工作台的轮次信号匹配（决策 15 的纯判定，票 67 扩展挂点）：从
// ChatWorkspaceView 拆出——视图只留事件循环，匹配规则在这里收口（可单测，
// 行为由 ChatWorkspaceViewRealtime/ChatWorkspaceViewHook 的工作台级用例钉住）。
// 纯函数：输入事件与上下文不被改动（不可变约定）。
import { requestSummarySchema, StreamEventType } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'
import { rejectionOf } from '@/components/agentRejections'

// TurnSignalContext 是匹配所需的取值：sessionID 是页面行 ID；interjectNotice
// 是插话侧的扩展匹配（票 67：值守挂起提醒挂在本机行上——notice.created
// 命中 interject.local_session_id、notice.updated 命中 hold_notice_id，
// 跟随行页的行 ID 对不上，由 useChatInterject 提供）。
export interface TurnSignalContext {
  sessionID: string
  interjectNotice: (ev: StreamEvent) => boolean
}

// isTurnFinishedNotice 一轮结束提醒（票 09）：载荷 kind=turn_finished。
export function isTurnFinishedNotice(ev: StreamEvent): boolean {
  if (ev.type !== StreamEventType.NoticeCreated) return false
  if (ev.payload === null || typeof ev.payload !== 'object') return false
  return (ev.payload as Record<string, unknown>).kind === 'turn_finished'
}

// isListTurnSignal 列表态（/chat）下值得重拉侧栏的轮次信号。
export function isListTurnSignal(ev: StreamEvent): boolean {
  return ev.type === StreamEventType.AgentMessage || isTurnFinishedNotice(ev)
}

// endedRowIDOf 宽松解析一条 agent.session_ended 载荷里的会话行 ID（票 35）。
function endedRowIDOf(payload: unknown): string {
  if (payload === null || typeof payload !== 'object') return ''
  const v = (payload as Record<string, unknown>).claude_session_id
  return typeof v === 'string' ? v : ''
}

// touchesCurrentSession 选出“本会话有轮次进展”的事件（决策 15）：本会话
// 的 agent.message、指向本会话的 notice.created、request.created/updated、
// agent.session_rejected / agent.session_ended（票 27/35）。票 67：挂起提醒
// 挂在本机行上——notice.created 命中 interject.local_session_id、
// notice.updated 命中 hold_notice_id 同样算（跟随行页靠这两条撑起横幅）。
export function touchesCurrentSession(ev: StreamEvent, ctx: TurnSignalContext): boolean {
  if (ctx.sessionID === '') return false
  if (ev.type === StreamEventType.AgentMessage) return ev.ref_id === ctx.sessionID
  if (ev.type === StreamEventType.NoticeUpdated) return ctx.interjectNotice(ev)
  if (ev.type === StreamEventType.NoticeCreated) {
    if (ev.payload === null || typeof ev.payload !== 'object') return false
    const payloadSession = (ev.payload as Record<string, unknown>).session
    return (
      (payloadSession !== null &&
        typeof payloadSession === 'object' &&
        (payloadSession as Record<string, unknown>).id === ctx.sessionID) ||
      ctx.interjectNotice(ev)
    )
  }
  if (ev.type === StreamEventType.RequestCreated || ev.type === StreamEventType.RequestUpdated) {
    const parsed = requestSummarySchema.safeParse(ev.payload)
    return parsed.success && parsed.data.session.id === ctx.sessionID
  }
  if (ev.type === StreamEventType.AgentSessionRejected) {
    return rejectionOf(ev.payload)?.sessionID === ctx.sessionID
  }
  if (ev.type === StreamEventType.AgentSessionEnded) {
    return ev.ref_id === ctx.sessionID || endedRowIDOf(ev.payload) === ctx.sessionID
  }
  return false
}
