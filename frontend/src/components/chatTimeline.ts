// 消息流时间线的合成纯逻辑（remote-agent 票 09/10）：消息（seq 升序）、
// 回显副本、审批痕迹与已决策卡按各自锚点合成一个渲染序列。纯函数：输入
// 数组不被改动，单测可直连（组件层集成在 SessionChatPanel.spec）。
import type { AgentMessage } from '@/api/schema'
import type { ChatEcho } from '@/components/chatEchoModel'
import type { ChatPermCard, ChatPermTrace } from '@/components/chatPermissions'
import type { InterjectionItem } from '@/components/chatInterjectModel'

// —— “本轮结束”系统行的收敛视图（票 34，spec 决策 42）——
// 服务端 result 事件落库的 system 行原文是“本轮结束（success，N 轮，耗时
// X.Xs）”：success 与轮数是实现细节，不是用户语言。网页把它收敛成
// “本轮结束 · X.Xs”，原文进悬浮 title。解析只在完整命中时生效——带错误
// 附言的行不收敛（错误信息必须完整可读，不能藏进 title），服务端格式变化
// 时回退原文渲染，不做猜测。

// TurnEndView 是解析结果：duration 保留服务端格式（含单位，如 “2.6s”）；
// stopped 标记用户主动停止的一轮（票 39，spec 决策 47）——subtype 是
// “已停止”，网页换用专门的收敛文案。
export interface TurnEndView {
  duration: string
  stopped: boolean
}

// TURN_END_RE 对齐代理侧 result 行的固定格式（agent/upload.go）：
// “本轮结束（<subtype>，<N> 轮，耗时 <X.X>s）”；错误附言以“：”接在括号
// 之后，带附言的不命中（错误信息必须完整可读）。subtype 捕获出来供
// stopped 判定（票 39：代理侧把用户请求的停止写成中文 subtype“已停止”）。
const TURN_END_RE = /^本轮结束（([^（）]*)，\d+ 轮，耗时 (\d+(?:\.\d+)?)s）$/

// turnEndOf 解析一条系统行文本：命中返回耗时视图，否则 null（调用方按
// 原文渲染）。
export function turnEndOf(text: string): TurnEndView | null {
  const match = TURN_END_RE.exec(text.trim())
  if (match === null) return null
  return { duration: `${match[2]}s`, stopped: match[1] === '已停止' }
}

// STOPPED_MARKER_TEXT 是 CLI 的英文打断标记（票 39，spec 决策 47）：旧代理
// 把它作为 user 行原样上传；新契约改由代理拦截、改写“已停止”的轮末系统行。
export const STOPPED_MARKER_TEXT = '[Request interrupted by user]'

// isStoppedMarker 报告一条消息行是不是旧数据的英文打断标记（user 行 + 正文
// 恰为标记全文）：是则网页渲染成安静的“已停止”系统提示，不再冒充用户
// 气泡。按全文精确匹配，取舍照实说：只有用户亲手敲下与 CLI 标记一字不差
// 的这句话，重载后才会被收敛成“已停止”——撞上的概率近乎为零，换来的是
// 旧数据不再漏出英文原文（票 39 验收明确要求该字样不再出现）。
export function isStoppedMarker(msg: Pick<AgentMessage, 'role' | 'text'>): boolean {
  return msg.role === 'user' && msg.text === STOPPED_MARKER_TEXT
}

// TimelineItem 是时间线上的一行：
// - message：持久化消息行（seq 升序）；
// - echo：发送回显副本——matchedSeq 命中的顶替同 seq 的持久化行（带
//   “已送达”徽标），未对账的（发送中/失败）永远排在最新处；
// - trace/card：审批事件（票 09）——落在请求发生的时刻（claude 停下来
//   等审批的位置），决策后的卡从底部卡区“随流上滚”到这里，后续消息排
//   在它之后；
// - interject：插话气泡（票 67）——落在创建时刻之后（按 created_at 与
//   消息行对位），排队中的自然在最末。
export type TimelineItem =
  | { kind: 'message'; key: string; msg: AgentMessage }
  | { kind: 'echo'; key: string; echo: ChatEcho }
  | { kind: 'trace'; key: string; trace: ChatPermTrace }
  | { kind: 'card'; key: string; card: ChatPermCard }
  | { kind: 'interject'; key: string; item: InterjectionItem }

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
// 票 67：插话按 created_at 落在“最后一条 created_at 不晚于它的消息”之后，
// 与审批事件同一批按位合并——审批在前、插话在后；排队中的插话自然落在
// 最末。
export function buildTimelineItems(
  messages: AgentMessage[],
  echoes: ChatEcho[],
  cards: ChatPermCard[],
  traces: ChatPermTrace[],
  interjections: InterjectionItem[] = [],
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
  const remarks = [...interjections].sort((a, b) => a.createdAt.localeCompare(b.createdAt))
  let remark = 0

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
    while (remark < remarks.length) {
      const item = remarks[remark]
      // 插话落在“最后一条 created_at 不晚于它的消息”之后：相等时刻消息
      // 在前（与审批痕迹相反——插话是那一刻留给下一轮的话）。
      if (item === undefined || item.createdAt >= msg.created_at) break
      items.push({ kind: 'interject', key: `interject-${item.id}`, item })
      remark += 1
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
  while (remark < remarks.length) {
    const item = remarks[remark]
    if (item === undefined) break
    items.push({ kind: 'interject', key: `interject-${item.id}`, item })
    remark += 1
  }
  for (const echo of echoes) {
    if (echo.matchedSeq === null) items.push({ kind: 'echo', key: `echo-${echo.id}`, echo })
  }
  return items
}
