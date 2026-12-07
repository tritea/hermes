// 值守等待窗口的判定（ADR-0012 收件箱卡片与提醒详情共用）：只有
// turn_finished、等待还没结束、且提醒足够新（挂起最长 600 秒 + 余量，
// 超过 11 分钟的旧提醒按已结束处理）才算“等待中”。判定只影响展示与
// 动作入口，状态权威在服务端的 hold_ended_at。
export interface HoldEntryView {
  kind: string
  createdAt: string
  holdEndedAt: string | null
}

const holdWindowMs = 11 * 60 * 1000

export function isHoldActive(entry: HoldEntryView, now: Date = new Date()): boolean {
  if (entry.kind !== 'turn_finished' || entry.holdEndedAt !== null) return false
  const at = Date.parse(entry.createdAt)
  return Number.isNaN(at) || now.getTime() - at <= holdWindowMs
}
