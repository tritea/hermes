// 消息流时间线的合成纯逻辑（remote-agent 票 09/10）：消息（seq 升序）、
// 回显副本、审批痕迹与已决策卡按各自锚点合成一个渲染序列。纯函数：输入
// 数组不被改动，单测可直连（组件层集成在 SessionChatPanel.spec）。
import type { AgentMessage } from '@/api/schema'
import type { ChatEcho } from '@/components/chatEchoModel'
import type { ChatPermCard, ChatPermTrace } from '@/components/chatPermissions'

// TimelineItem 是时间线上的一行：
// - message：持久化消息行（seq 升序）；
// - echo：发送回显副本——matchedSeq 命中的顶替同 seq 的持久化行（带
//   “已送达”徽标），未对账的（发送中/失败）永远排在最新处；
// - trace/card：审批事件（票 09）——落在请求发生的时刻（claude 停下来
//   等审批的位置），决策后的卡从底部卡区“随流上滚”到这里，后续消息排
//   在它之后。
export type TimelineItem =
  | { kind: 'message'; key: string; msg: AgentMessage }
  | { kind: 'echo'; key: string; echo: ChatEcho }
  | { kind: 'trace'; key: string; trace: ChatPermTrace }
  | { kind: 'card'; key: string; card: ChatPermCard }

// ApprovalEntry 是一条“审批事件”：来源可以是挂载拉的痕迹（渲染成
// system 行）或会话内决策后的卡（渲染成已决策卡，信息更全）。同一请求
// id 只保留一份，卡优先（痕迹来自挂载拉取、卡来自实时决策，互相去重）。
interface ApprovalEntry {
  id: string
  createdAt: string
  card: ChatPermCard | null
  trace: ChatPermTrace | null
}

// echoForSeq 找到顶替某条持久化行的回显副本。
function echoForSeq(echoes: ChatEcho[], seq: number): ChatEcho | null {
  return echoes.find((e) => e.matchedSeq === seq) ?? null
}

// buildTimelineItems 合成时间线。createdAt 用 RFC3339 文本比较（同为 UTC
// 格式，字典序即时序）；同一时刻消息在前（痕迹是那一刻之后的旁观说明）。
export function buildTimelineItems(
  messages: AgentMessage[],
  echoes: ChatEcho[],
  cards: ChatPermCard[],
  traces: ChatPermTrace[],
): TimelineItem[] {
  const byID = new Map<string, ApprovalEntry>()
  for (const trace of traces) {
    byID.set(trace.id, { id: trace.id, createdAt: trace.createdAt, card: null, trace })
  }
  for (const card of cards) {
    if (card.status === 'pending') continue // pending 卡留在底部卡区（位置固定）
    const previous = byID.get(card.id)
    byID.set(card.id, {
      id: card.id,
      createdAt: previous?.createdAt ?? card.createdAt,
      card,
      trace: null,
    })
  }
  const approvals = [...byID.values()].sort((a, b) => a.createdAt.localeCompare(b.createdAt))

  const items: TimelineItem[] = []
  let at = 0
  for (const msg of messages) {
    const echo = echoForSeq(echoes, msg.seq)
    if (echo !== null) {
      items.push({ kind: 'echo', key: `echo-${echo.id}`, echo })
      continue // 副本顶替持久化行，不重复渲染
    }
    while (at < approvals.length) {
      const entry = approvals[at]
      if (entry === undefined || entry.createdAt > msg.created_at) break
      if (entry.card !== null) items.push({ kind: 'card', key: `card-${entry.id}`, card: entry.card })
      else if (entry.trace !== null) items.push({ kind: 'trace', key: `trace-${entry.id}`, trace: entry.trace })
      at += 1
    }
    items.push({ kind: 'message', key: `msg-${msg.seq}`, msg })
  }
  while (at < approvals.length) {
    const entry = approvals[at]
    if (entry === undefined) break
    if (entry.card !== null) items.push({ kind: 'card', key: `card-${entry.id}`, card: entry.card })
    else if (entry.trace !== null) items.push({ kind: 'trace', key: `trace-${entry.id}`, trace: entry.trace })
    at += 1
  }
  for (const echo of echoes) {
    if (echo.matchedSeq === null) items.push({ kind: 'echo', key: `echo-${echo.id}`, echo })
  }
  return items
}
