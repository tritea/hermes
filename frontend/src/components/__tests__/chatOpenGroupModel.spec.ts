// 置顶组“打开着的对话”的纯模型用例（票 60）：行序（运行中/等你确认在
// 前、空闲在后，组内按最近活动倒序）、行解剖与树的已知行同源（标题回退
// 与短标识同名判定一致）。输入数组不被改动。
import { describe, expect, it } from 'vitest'
import { openConversationRows } from '@/components/chatSidebarModel'
import type { ResumableSession, SessionSummary } from '@/api/schema'

function row(overrides: Partial<SessionSummary> = {}): SessionSummary {
  const base: SessionSummary = {
    id: 's-1',
    state: 'idle',
    project_name: 'hermes',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    pending_requests: 0,
    source: 'agent',
    token_name: '工作机',
    last_event_at: new Date(Date.now() - 60_000).toISOString(),
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
  return { ...base, title: overrides.title ?? (overrides.display_name ?? 'hermes') }
}

const now = new Date('2026-12-19T12:00:00Z')
// t 的桩：模型只用它兜“未命名对话”，用键名回收即可辨认。
const t = ((key: string) => `「${key}」`) as (key: string) => string

describe('openConversationRows（置顶组的行视图）', () => {
  it('运行中/等你确认在前、空闲在后；组内按最近活动倒序', () => {
    const rows = openConversationRows(
      [
        row({ id: 'idle-old', display_name: '空闲旧', last_event_at: '2026-12-19T10:00:00Z' }),
        row({ id: 'idle-new', display_name: '空闲新', last_event_at: '2026-12-19T11:30:00Z' }),
        row({ id: 'waiting', state: 'waiting', display_name: '等你确认', last_event_at: '2026-12-19T09:00:00Z' }),
        row({ id: 'running', state: 'running', display_name: '运行中', last_event_at: '2026-12-19T08:00:00Z' }),
      ],
      now,
      t,
    )
    // 活跃组内也是最近活动倒序：等你确认（09:00）比运行中（08:00）新。
    expect(rows.map((r) => r.title)).toEqual(['等你确认', '运行中', '空闲新', '空闲旧'])
  })

  it('行视图与树的已知行同源：活跃标记、时间与取消（停止）判定一致', () => {
    const rows = openConversationRows(
      [
        row({ id: 'r', state: 'running', display_name: '运行中' }),
        row({ id: 'w', state: 'waiting', display_name: '等你确认' }),
        row({ id: 'i', state: 'idle', display_name: '空闲' }),
      ],
      now,
      t,
    )
    const byId = new Map(rows.map((r) => [r.id, r]))
    expect(byId.get('r')).toMatchObject({ active: true, cancellable: true, state: 'running', kind: 'known' })
    expect(byId.get('w')).toMatchObject({ active: true, cancellable: true, state: 'waiting' })
    expect(byId.get('i')).toMatchObject({ active: false, cancellable: false, state: 'idle' })
  })

  it('目录分页里有同键记录时，标题回退到第一句话（与树同一把尺）；没有就保持未命名', () => {
    const target = row({ id: 'x', display_name: '', title: '', session_key: 'key-x' })
    const matched = new Map<string, ResumableSession>([
      ['key-x', { session_id: 'key-x', display_name: '', summary: '第一句话', created_at: '2026-12-19T00:00:00Z', interactive: false }],
    ])
    const withSummary = openConversationRows([target], now, t, matched)
    expect(withSummary[0]!.title).toBe('第一句话')
    const without = openConversationRows([target], now, t)
    expect(without[0]!.title).toBe('「agentPanel.untitledSession」')
  })

  it('同名会话都带短标识（与树同一把尺），输入数组不被改动', () => {
    const input = [
      row({ id: 'a', display_name: '同名', short_key: 'aaaa' }),
      row({ id: 'b', display_name: '同名', short_key: 'bbbb' }),
    ]
    const snapshot = [...input]
    const rows = openConversationRows(input, now, t)
    expect(input).toEqual(snapshot)
    expect(rows.every((r) => r.showKey)).toBe(true)
  })
})
