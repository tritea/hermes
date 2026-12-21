// 插话的纯函数模型（票 67）：本机行上的指令列表 → 插话气泡、说明文案键、
// 回显去重与挂起倒计时。纯函数：输入数组与对象全程不被改动（不可变约定），
// 单测直连（组件层集成在 SessionChatPanel.spec 与 ChatTimelineRow.spec）。
import type { AgentMessage, Instruction } from '@/api/schema'
import { interjectionEchoText } from '@/components/chatInterjectDelivery'

// InterjectionItem 是一条插话气泡：来自本机行指令列表（含收件箱下的指令，
// 见 api.md 第 8 节）。cancelled/expired 也保留——气泡要显示终态，不能
// 凭空消失。
export interface InterjectionItem {
  id: string
  text: string
  // 封闭词汇：queued / delivered / cancelled / expired（未知取值原样保留，
  // 状态行按“已过期”以外的未知词回退 queued 文案之前先兜底）。
  status: string
  // 送达途径：""（未送达）、turn_end（一轮结束带给）、followup（挂起中续做）、
  // inbox（票 69：已写进电脑上的会话收件箱，立即送达）。
  deliveredVia: string
  createdAt: string
  // delivered_at：送达时刻（RFC3339），未送达为 null。
  deliverableAt: string | null
}

// interjectionItemsOf 把本机行的指令列表收成插话气泡（新建在前的不做排序，
// 顺序交给时间线合成；输入数组不被改动）。
export function interjectionItemsOf(instructions: readonly Instruction[]): InterjectionItem[] {
  return instructions.map((item) => ({
    id: item.id,
    text: item.body,
    status: item.status,
    deliveredVia: item.delivered_via,
    createdAt: item.created_at,
    deliverableAt: item.delivered_at,
  }))
}

// interjectNoteKey 是插话输入框说明行的文案键（规划 §1.6）：按本机行状态
// 变——running/waiting 一轮正在跑、idle 空闲要等下次动作、ended 已关。
// offline（代理离线 → noteOffline）与 no-hook（noteNoFollow/noHook）由
// 调用方按详情与远程助手快照另行判定，不进本函数。
export function interjectNoteKey(interject: { state?: string | null } | null | undefined): string {
  if (interject === null || interject === undefined) return ''
  if (interject.state === 'idle') return 'chatInterject.noteIdle'
  if (interject.state === 'ended') return 'chatInterject.noteEnded'
  return 'chatInterject.noteRunning'
}

// INTERJECTION_ECHO_WINDOW_MS 是回显去重的时间窗（2 分钟）：Stop 的 block
// 回应里的 reason 若原样出现在记录文件里，跟随通道会把它当一条 user 行
// 传上来，与气泡重复；内容恰为“固定说明 + 换行 + 某条已送达插话的正文”
// 且时间相差窗口内才判重复（票 67 审查修复 2：不按光秃秃的正文全等去重，
// 免得电脑上随手输入的同文短句被误吞）。
export const INTERJECTION_ECHO_WINDOW_MS = 120_000

// isInterjectionEcho 报告一条消息行是不是某条已送达插话的回显：user 行、
// 内容与该插话的记录形态一致、消息时刻与送达时刻相差 2 分钟内。记录形态
// 按通道分两种（票 69）：hook 通道（turn_end/followup）是 Stop 回应带出来
// 的“固定说明 + 换行 + 正文”（票 67 审查修复 2 的整段对法）；收件箱通道
// （inbox）投递不带固定说明（计划 §1.5），记录文件里就是光秃秃的正文，按
// 正文全等对。created_at 解析失败保守按“不重复”收（宁可见到重复，不吞掉
// 真消息）。
export function isInterjectionEcho(msg: Pick<AgentMessage, 'role' | 'text' | 'created_at'>, items: readonly InterjectionItem[]): boolean {
  if (msg.role !== 'user') return false
  const messageAt = Date.parse(msg.created_at)
  if (Number.isNaN(messageAt)) return false
  return items.some((item) => {
    if (item.status !== 'delivered' || item.deliverableAt === null) return false
    const expected = item.deliveredVia === 'inbox' ? item.text : interjectionEchoText(item.text)
    if (msg.text !== expected) return false
    const deliveredAt = Date.parse(item.deliverableAt)
    if (Number.isNaN(deliveredAt)) return false
    return Math.abs(messageAt - deliveredAt) <= INTERJECTION_ECHO_WINDOW_MS
  })
}

// secondsLeft 是挂起横幅的剩余秒数（到点后不为负）。RFC3339 解析失败按
// 0 收——横幅立即转“这次的等待已经结束”，不显示猜测的倒计时。
export function secondsLeft(until: string, now: number): number {
  const at = Date.parse(until)
  if (Number.isNaN(at)) return 0
  return Math.max(0, Math.ceil((at - now) / 1000))
}

// interjectionStatusKey 是气泡状态行的文案键（规划 §1.6）：排队中、已送达
// （按送达途径分三句：立即送达 inbox（票 69）/ 挂起中续做 followup / 一轮
// 结束 turn_end）、已撤销、已过期；未知状态回退“排队中”（服务端新增词汇
// 时旧前端不把状态行渲染成空白）。
export function interjectionStatusKey(item: Pick<InterjectionItem, 'status' | 'deliveredVia'>): string {
  if (item.status === 'delivered') {
    if (item.deliveredVia === 'inbox') return 'chatInterject.deliveredInbox'
    return item.deliveredVia === 'followup' ? 'chatInterject.deliveredFollowup' : 'chatInterject.deliveredTurnEnd'
  }
  if (item.status === 'cancelled') return 'chatInterject.cancelled'
  if (item.status === 'expired') return 'chatInterject.expired'
  return 'chatInterject.queued'
}

// interjectionPending 报告一条插话还能不能撤销：只有排队中的可以（已送达
// /已撤销/已过期都是终态）。
export function interjectionPending(item: Pick<InterjectionItem, 'status'>): boolean {
  return item.status === 'queued'
}
