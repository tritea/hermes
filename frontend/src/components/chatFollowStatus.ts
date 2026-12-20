// 跟随状态行的档位计算（票 64，契约 C5：只读现有的消息接口，不加字段）。
// 对话里有 origin=local_window 的消息（GLOSSARY 的本机窗口写入，页面渲染
// “本机窗口”徽标）时，对话区顶部一行“电脑上的窗口：刚刚/N 分钟前/N 小时
// 前有更新”，取最近一条这类消息的 created_at；30 秒的刷新节拍在
// SessionChatPanel（nowTick），渲染在 ChatFollowStatus。纯函数：输入数组
// 不被改动（不可变约定）。
import type { AgentMessage } from '@/api/schema'

// FollowStatus 是状态行的三档形态：none=没有可显示的本机窗口更新（组件
// 不渲染任何节点）；just=不足 1 分钟；minutes/hours=n 是整档数（N 分钟前
// /N 小时前）。
export type FollowStatus = { kind: 'none' } | { kind: 'just' } | { kind: 'minutes'; n: number } | { kind: 'hours'; n: number }

// 档位边界（毫秒，票 64 方案 E）：不足 1 分钟是“刚刚”，不足 60 分钟是
// “N 分钟前”，否则“N 小时前”。
const MINUTE_MS = 60_000
const HOUR_MS = 60 * MINUTE_MS

// latestLocalWindowAt 取本机窗口消息里最大的 created_at（毫秒）；时间解析
// 不了的行忽略；没有可用的行返回 null。
function latestLocalWindowAt(messages: readonly AgentMessage[]): number | null {
  let latest: number | null = null
  for (const message of messages) {
    if (message.origin !== 'local_window') continue
    const at = Date.parse(message.created_at)
    if (Number.isNaN(at)) continue
    if (latest === null || at > latest) latest = at
  }
  return latest
}

// followStatusOf 由消息列表与当前时刻（毫秒）算出状态行档位。时间戳落在
// now 之后（时钟偏差）按“刚刚”处理——比 1 分钟更近一律算刚更新。
export function followStatusOf(messages: readonly AgentMessage[], now: number): FollowStatus {
  const latest = latestLocalWindowAt(messages)
  if (latest === null) return { kind: 'none' }
  const elapsedMs = now - latest
  if (elapsedMs < MINUTE_MS) return { kind: 'just' }
  if (elapsedMs < HOUR_MS) return { kind: 'minutes', n: Math.floor(elapsedMs / MINUTE_MS) }
  return { kind: 'hours', n: Math.floor(elapsedMs / HOUR_MS) }
}
