// 对话工作台列表行的纯逻辑用例（remote-agent 票 08）：展示名兜底优先级、
// 状态徽标文案键与远程来源判定。输入不被改动的约定顺带钉住。
import { describe, expect, it } from 'vitest'
import { isRemoteSession, sessionActivityISO, sessionDisplayName, stateLabelKey } from '@/components/chatWorkspaceModel'
import type { SessionSummary } from '@/api/schema'

function row(overrides: Partial<SessionSummary> = {}): SessionSummary {
  return {
    id: 'sess-1',
    project_name: 'hermes',
    title: '',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    state: 'running',
    source: 'agent',
    ...overrides,
  }
}

describe('chatWorkspaceModel（票 08）', () => {
  it('sessionDisplayName：display_name 优先，回退 title → 项目名 → 会话 ID', () => {
    expect(sessionDisplayName(row())).toBe('hermes')
    expect(sessionDisplayName(row({ display_name: '', title: '我的标题' }))).toBe('我的标题')
    expect(sessionDisplayName(row({ display_name: '', title: '', project_name: 'blog' }))).toBe('blog')
    expect(sessionDisplayName(row({ display_name: '', title: '', project_name: undefined }))).toBe('sess-1')
  })

  it('stateLabelKey：封闭词汇映射文案键，缺键与未知取值返回 null（不渲染徽标）', () => {
    expect(stateLabelKey('running')).toBe('sessions.stateRunning')
    expect(stateLabelKey('waiting')).toBe('sessions.stateWaiting')
    expect(stateLabelKey('idle')).toBe('sessions.stateIdle')
    expect(stateLabelKey('ended')).toBe('sessions.stateEnded')
    expect(stateLabelKey(undefined)).toBeNull()
    expect(stateLabelKey('weird')).toBeNull()
  })

  it('isRemoteSession：source=agent 才是远程，缺键按 hook 收', () => {
    expect(isRemoteSession(row({ source: 'agent' }))).toBe(true)
    expect(isRemoteSession(row({ source: 'hook' }))).toBe(false)
    expect(isRemoteSession(row({ source: undefined }))).toBe(false)
  })

  // ui 评审修复 3【中】：列表行的相对时间取值。服务端的 agent 链路目前
  // 不回填 last_event_at（恒为 null），只认它列表行就永远没有时间——回退
  // created_at 兜底，两者都缺（旧服务端）给空串，调用方不渲染。
  it('sessionActivityISO：last_event_at 优先，null/缺键回退 created_at，都缺为空串', () => {
    expect(sessionActivityISO(row({ last_event_at: '2026-01-02T00:00:00Z', created_at: '2026-01-01T00:00:00Z' }))).toBe(
      '2026-01-02T00:00:00Z',
    )
    expect(sessionActivityISO(row({ last_event_at: null, created_at: '2026-01-01T00:00:00Z' }))).toBe('2026-01-01T00:00:00Z')
    expect(sessionActivityISO(row({ last_event_at: undefined, created_at: '2026-01-01T00:00:00Z' }))).toBe('2026-01-01T00:00:00Z')
    expect(sessionActivityISO(row({ last_event_at: null, created_at: undefined }))).toBe('')
  })

  it('输入数组与对象不被改动（不可变约定）', () => {
    const original = row()
    const snapshot = { ...original }
    sessionDisplayName(original)
    stateLabelKey(original.state)
    isRemoteSession(original)
    expect(original).toEqual(snapshot)
  })
})
