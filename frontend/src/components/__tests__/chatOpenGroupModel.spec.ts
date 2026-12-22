// 置顶组“打开着的对话”的纯模型用例（票 60；票 68 统一对话）：数据源是
// 统一对话列表（Conversation），行序（state 为 running/waiting 在前、空闲
// 在后，组内按 driver.updated_at 倒序）、行视图与树的已知行同源
// （conversationRowView）、按 conversation_id 匹配电脑条目回填第一句话。
// 输入数组不被改动。
import { describe, expect, it } from 'vitest'
import type { Conversation } from '@/api/conversationSchema'
import type { ResumableSession } from '@/api/schema'
import { openConversationRows } from '@/components/chatSidebarModel'

function row(overrides: Partial<Conversation> = {}): Conversation {
  const driverState = overrides.driver?.state ?? 'none'
  return {
    id: 'conv-1',
    session_key: 'key-1',
    cwd: '/x/hermes',
    project_name: 'hermes',
    title: '统一对话',
    display_name: '统一对话',
    last_prompt: '',
    short_key: 'c3d4',
    sub_agent: false,
    web_session_id: 'web-1',
    local_session_id: null,
    view_only: false,
    state: 'idle',
    pending_requests: 0,
    driver: { state: driverState, agent_online: true, updated_at: new Date(Date.now() - 60_000).toISOString() },
    created_at: '2026-01-01T00:00:00Z',
    agent_id: 'ag-1',
    row_ids: ['web-1'],
    ...overrides,
  }
}

const now = new Date('2026-12-19T12:00:00Z')
// t 的桩：模型只用它兜“未命名对话”，用键名回收即可辨认。
const t = ((key: string) => `「${key}」`) as (key: string) => string

describe('openConversationRows（置顶组的行视图）', () => {
  it('state 为 running/waiting 的在前、空闲在后；组内按最近更新时间倒序', () => {
    const rows = openConversationRows(
      [
        row({ id: 'idle-old', title: '空闲旧', state: 'idle', driver: { state: 'none', agent_online: true, updated_at: '2026-12-19T10:00:00Z' } }),
        row({ id: 'idle-new', title: '空闲新', state: 'idle', driver: { state: 'none', agent_online: true, updated_at: '2026-12-19T11:30:00Z' } }),
        row({ id: 'waiting', title: '等你确认', state: 'waiting', driver: { state: 'web_running', agent_online: true, updated_at: '2026-12-19T09:00:00Z' } }),
        row({ id: 'running', title: '运行中', state: 'running', driver: { state: 'web_running', agent_online: true, updated_at: '2026-12-19T08:00:00Z' } }),
      ],
      now,
      t,
    )
    // 活跃组内也是最近活动倒序：等你确认（09:00）比运行中（08:00）新。
    expect(rows.map((r) => r.title)).toEqual(['等你确认', '运行中', '空闲新', '空闲旧'])
  })

  it('行视图与树的已知行同源：活跃标记看 driver、停止只看 web_running', () => {
    const rows = openConversationRows(
      [
        row({ id: 'r', title: '网页运行中', state: 'running', driver: { state: 'web_running', agent_online: true, updated_at: '2026-12-19T10:00:00Z' } }),
        row({ id: 'w', title: '电脑上等你', state: 'waiting', driver: { state: 'local_waiting', agent_online: true, updated_at: '2026-12-19T10:00:00Z' } }),
        row({ id: 'l', title: '电脑上在跑', state: 'running', driver: { state: 'local_running', agent_online: true, updated_at: '2026-12-19T10:00:00Z' } }),
        row({ id: 'i', title: '空闲', state: 'idle', driver: { state: 'none', agent_online: true, updated_at: '2026-12-19T10:00:00Z' } }),
      ],
      now,
      t,
    )
    const byId = new Map(rows.map((r) => [r.id, r]))
    expect(byId.get('r')).toMatchObject({ active: true, cancellable: true, state: 'running', kind: 'known', driver: 'web_running' })
    expect(byId.get('w')).toMatchObject({ active: true, cancellable: false, state: 'waiting', driver: 'local_waiting' })
    expect(byId.get('l')).toMatchObject({ active: true, cancellable: false, driver: 'local_running' })
    expect(byId.get('i')).toMatchObject({ active: false, cancellable: false, state: 'idle', driver: 'none' })
  })

  it('目录分页里有同 conversation_id 的条目时，标题回退到第一句话；没有就保持未命名', () => {
    const target = row({ id: 'conv-x', title: '' })
    const matched = new Map<string, ResumableSession>([
      ['conv-x', { session_id: 'uuid-x', display_name: '', summary: '第一句话', created_at: '2026-12-19T00:00:00Z', interactive: false, folder: '/x/hermes', conversation_id: 'conv-x' }],
    ])
    const withSummary = openConversationRows([target], now, t, matched)
    expect(withSummary[0]!.title).toBe('第一句话')
    const without = openConversationRows([target], now, t)
    expect(without[0]!.title).toBe('「agentPanel.untitledSession」')
  })

  it('同名会话都带短标识（与树同一把尺），输入数组不被改动', () => {
    const input = [
      row({ id: 'a', title: '同名', short_key: 'aaaa' }),
      row({ id: 'b', title: '同名', short_key: 'bbbb' }),
    ]
    const snapshot = JSON.parse(JSON.stringify(input)) as unknown
    const rows = openConversationRows(input, now, t)
    expect(JSON.parse(JSON.stringify(input))).toEqual(snapshot)
    expect(rows.every((r) => r.showKey)).toBe(true)
  })
})