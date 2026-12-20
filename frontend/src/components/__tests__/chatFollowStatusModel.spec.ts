// 跟随状态行的档位计算用例（票 64，契约 C5：只读现有消息接口，不加字段）。
// 档位边界钉死：不足 1 分钟是“刚刚”，不足 60 分钟是“N 分钟前”，否则
// “N 小时前”；只认 origin=local_window 的消息（GLOSSARY 的本机窗口写入），
// 取最大的 created_at，解析不了的行忽略。
//（文件名带 Model：规划原名 chatFollowStatus.spec.ts 与组件用例
// ChatFollowStatus.spec.ts 在 Windows 大小写不分的盘上是同一个名字，两份
// 用例并存只能给纯函数这份换名——组件用例保持与 .vue 同名的仓库惯例。）
import { describe, expect, it } from 'vitest'
import { followStatusOf } from '@/components/chatFollowStatus'
import type { AgentMessage } from '@/api/schema'

// NOW 是固定的“当前时刻”，用例的 created_at 都相对它造（不依赖真实时钟）。
const NOW = Date.parse('2026-12-20T12:00:00Z')

function localWindowRow(seq: number, createdAt: string, overrides: Partial<AgentMessage> = {}): AgentMessage {
  return {
    seq,
    role: 'user',
    content_type: 'text',
    text: `旧窗口-${seq}`,
    created_at: createdAt,
    origin: 'local_window',
    ...overrides,
  }
}

describe('followStatusOf（票 64 跟随状态行的档位）', () => {
  it('没有本机窗口消息返回 none：空列表、无 origin 的行都算没有', () => {
    expect(followStatusOf([], NOW)).toEqual({ kind: 'none' })
    expect(
      followStatusOf([{ seq: 1, role: 'user', content_type: 'text', text: '网页消息', created_at: '2026-12-20T11:59:59Z' }], NOW),
    ).toEqual({ kind: 'none' })
  })

  it('30 秒前是“刚刚”', () => {
    const messages = [localWindowRow(1, new Date(NOW - 30_000).toISOString())]
    expect(followStatusOf(messages, NOW)).toEqual({ kind: 'just' })
  })

  it('整 1 分钟是 1 分钟前（边界：60 秒整不再算“刚刚”）', () => {
    const messages = [localWindowRow(1, new Date(NOW - 60_000).toISOString())]
    expect(followStatusOf(messages, NOW)).toEqual({ kind: 'minutes', n: 1 })
  })

  it('59 分 59 秒是 59 分钟前（分钟档内最大的一格）', () => {
    const messages = [localWindowRow(1, new Date(NOW - (59 * 60 + 59) * 1000).toISOString())]
    expect(followStatusOf(messages, NOW)).toEqual({ kind: 'minutes', n: 59 })
  })

  it('整 60 分钟是 1 小时前（边界：60 分整不再算分钟档）', () => {
    const messages = [localWindowRow(1, new Date(NOW - 3_600_000).toISOString())]
    expect(followStatusOf(messages, NOW)).toEqual({ kind: 'hours', n: 1 })
  })

  it('取多条本机窗口消息里最近的一条（与数组顺序无关）', () => {
    const messages = [
      localWindowRow(1, new Date(NOW - 90 * 60_000).toISOString()),
      localWindowRow(2, new Date(NOW - 2 * 60_000).toISOString()),
      localWindowRow(3, new Date(NOW - 30 * 60_000).toISOString()),
    ]
    expect(followStatusOf(messages, NOW)).toEqual({ kind: 'minutes', n: 2 })
  })

  it('created_at 解析不了的行忽略；无 origin 的行再新也不算', () => {
    const messages = [
      localWindowRow(1, 'not-a-timestamp'),
      localWindowRow(2, ''),
      { seq: 3, role: 'user', content_type: 'text', text: '网页消息', created_at: new Date(NOW - 5_000).toISOString() },
    ]
    expect(followStatusOf(messages, NOW)).toEqual({ kind: 'none' })
  })

  it('坏时间行忽略后，其余本机窗口消息仍参与取最近一条', () => {
    const messages = [localWindowRow(1, 'not-a-timestamp'), localWindowRow(2, new Date(NOW - 2 * 3_600_000).toISOString())]
    expect(followStatusOf(messages, NOW)).toEqual({ kind: 'hours', n: 2 })
  })
})
