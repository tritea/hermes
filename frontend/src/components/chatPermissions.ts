// 对话内权限卡的列表纯逻辑（remote-agent 票 09）：pending 卡的增删改与
// 已决策态的映射。组件（SessionChatPanel）只做 IO 与挂载，数组操作全部
// 在这里以不可变方式实现，单测钉住行为。
import type { AgentChallenge, RequestSummary } from '@/api/schema'

// ChatPermCard 与 ChatPermTrace 是消息流里两类权限痕迹：
// - 卡：pending 请求（可就地决策），决策后转已决策态继续留在流里；
// - 痕迹（trace）：进入页面前已终态的历史请求（用户离开期间 claude 等
//   审批/超时/被决策的过程），以 system 行插进消息流，用户回来才看得懂
//   claude 为什么停过（2026-12-12 场景 A）。
// ChallengeState 是代理挑战的本地验签结果（票 24 方向 2）：
//   verified = 已配对且 proxy_sig 验证通过；invalid = 验证失败（可能被篡改）；
//   no_pairing = 本机没有配对（无法验证）；undefined = 没有挑战（旧助手）。
export type ChallengeState = 'verified' | 'invalid' | 'no_pairing'

export interface ChatPermCard {
  id: string
  toolName: string
  summary: string
  createdAt: string
  waitUntil: string | null
  secondsLeft: number
  status: 'pending' | 'approved' | 'denied' | 'timeout' | 'handled'
  deciding: boolean
  contentText: string
  // 票 24：挑战原文与本地验签结果（详情拉到后才填）。
  challenge?: AgentChallenge
  challengeState?: ChallengeState
  toolInput?: unknown
  // 票 27：代理本机风险分级（green/yellow/red），详情拉到后填；red 时
  // 卡片显示醒目警示条。
  agentRisk?: string
  // 票 28：请求来自远程助手会话（来源接入码 purpose=agent）。只有这类
  // 权限请求显示“本对话内不再询问”。
  agentSession?: boolean
  // 票 28：本次放行带了“本对话内不再询问”——决策痕迹据此区分“已允许”
  // 与“本次对话内已允许”。
  rememberTool?: boolean
}

export interface ChatPermTrace {
  id: string
  toolName: string
  status: string
  createdAt: string
}

// permDecidedStatusOf 把请求行的状态映射成卡片的已决策态：pending 返回
// null（还是待处理）；封闭词汇之外的状态归入 handled（如实显示“已处理”）。
export function permDecidedStatusOf(status: string): ChatPermCard['status'] | null {
  if (status === 'pending') return null
  if (status === 'approved') return 'approved'
  if (status === 'denied') return 'denied'
  if (status === 'denied_timeout' || status === 'expired') return 'timeout'
  return 'handled'
}

// upsertPermCard 把一条 pending 摘要并进卡片列表：已存在按 id 原地更新
// （剩余窗口随 request.updated 刷新）；不存在则追加到尾部——卡片区渲染
// 按列表序，后到的请求排在更下面。
export function upsertPermCard(cards: ChatPermCard[], item: RequestSummary): ChatPermCard[] {
  const card: ChatPermCard = {
    id: item.id,
    toolName: item.tool_name,
    summary: item.summary,
    createdAt: item.created_at,
    waitUntil: item.wait_until ?? null,
    secondsLeft: item.seconds_left,
    status: 'pending',
    deciding: false,
    contentText: '',
    agentSession: item.token.purpose === 'agent',
  }
  const index = cards.findIndex((it) => it.id === item.id)
  if (index === -1) return [...cards, card]
  const next = [...cards]
  const previous = next[index]
  if (previous === undefined) return next
  // 更新保留已拉到的正文与在途决策标记（request.updated 不携带这些）。
  next[index] = {
    ...card,
    contentText: previous.contentText,
    deciding: previous.deciding,
    challenge: previous.challenge,
    challengeState: previous.challengeState,
    toolInput: previous.toolInput,
    agentRisk: previous.agentRisk,
    agentSession: previous.agentSession ?? (item.token.purpose === 'agent'),
    rememberTool: previous.rememberTool,
  }
  return next
}

// markPermDecided 把一张卡转已决策态：找不到或已不是 pending 时原样返回
// （幂等——本地决策与 request.updated 对账可能先后各来一次）。
export function markPermDecided(cards: ChatPermCard[], id: string, status: ChatPermCard['status']): ChatPermCard[] {
  const index = cards.findIndex((it) => it.id === id)
  if (index === -1) return cards
  const current = cards[index]
  if (current === undefined || current.status !== 'pending') return cards
  const next = [...cards]
  next[index] = { ...current, status, deciding: false }
  return next
}

// removePermCard 收走一张卡（决策冲突且无法确认终态时兜底）。
export function removePermCard(cards: ChatPermCard[], id: string): ChatPermCard[] {
  return cards.filter((it) => it.id !== id)
}

// toPermTraces 把已终态请求行映射成消息流痕迹：调用方负责排序与上限
// （“最多展示最近 N 条”），这里只做逐条映射。
export function toPermTraces(items: RequestSummary[]): ChatPermTrace[] {
  return items.map((it) => ({ id: it.id, toolName: it.tool_name, status: it.status, createdAt: it.created_at }))
}

// traceLabelKey 痕迹行的文案键：按终态取词（已批准/已拒绝/超时自动拒绝/
// 其他终态统一“已处理”），插值 {tool} 由 i18n 层负责。
export function traceLabelKey(status: string): string {
  if (status === 'approved') return 'sessions.chatTraceApproved'
  if (status === 'denied') return 'sessions.chatTraceDenied'
  if (status === 'denied_timeout' || status === 'expired') return 'sessions.chatTraceTimeout'
  return 'sessions.chatTraceHandled'
}
