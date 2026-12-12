// 对话工作台列表行的纯逻辑用例（remote-agent 票 08 + 票 13）：展示名兜底
// 优先级、状态徽标文案键、远程来源判定，以及票 13 的按文件夹分组（组键、
// 组头文案、组内排序与组间排序）。输入不被改动的约定顺带钉住。
import { describe, expect, it } from 'vitest'
import {
  groupLabel,
  groupSessions,
  isRemoteSession,
  sessionActivityISO,
  sessionDisplayName,
  sessionGroupKey,
  stateLabelKey,
} from '@/components/chatWorkspaceModel'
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

// 票 13（spec 决策 19）：会话列表按文件夹分组——组键是目录路径，组头显示
// 路径末段/项目名，组内按最近活动倒序，组间按组内最新活动倒序。
describe('会话分组（票 13，spec 决策 19）', () => {
  it('sessionGroupKey：cwd 优先，旧服务端缺 cwd 回退项目名，都缺空串', () => {
    expect(sessionGroupKey(row({ cwd: 'C:/work/demo', project_name: 'demo' }))).toBe('C:/work/demo')
    expect(sessionGroupKey(row({ cwd: undefined, project_name: 'demo' }))).toBe('demo')
    expect(sessionGroupKey(row({ cwd: undefined, project_name: undefined }))).toBe('')
    expect(sessionGroupKey(row({ cwd: '', project_name: undefined }))).toBe('')
  })

  it('groupLabel：取路径末段（Windows/Unix 分隔符都认），项目名兜底时原样返回', () => {
    expect(groupLabel('C:/work/demo/subproj')).toBe('subproj')
    expect(groupLabel('E:\\Workspace\\golang\\hermes')).toBe('hermes')
    expect(groupLabel('demo')).toBe('demo')
    expect(groupLabel('')).toBe('')
  })

  it('groupSessions：按组键分桶，组内按最近活动倒序（last_event_at 优先）', () => {
    const sessions = [
      row({ id: 'old', cwd: 'C:/w', last_event_at: '2026-01-01T00:00:00Z', created_at: '2026-01-01T00:00:00Z' }),
      row({ id: 'new', cwd: 'C:/w', last_event_at: '2026-01-03T00:00:00Z', created_at: '2026-01-01T00:00:00Z' }),
      row({ id: 'mid', cwd: 'C:/w', last_event_at: null, created_at: '2026-01-02T00:00:00Z' }),
    ]
    const groups = groupSessions(sessions)
    expect(groups).toHaveLength(1)
    // 组内最新活动在前。
    expect(groups[0]!.rows.map((s) => s.id)).toEqual(['new', 'mid', 'old'])
  })

  it('groupSessions：无 last_event_at 回退 created_at；都缺沉底（排在有时间的后面）', () => {
    const sessions = [
      row({ id: 'no-time', cwd: 'C:/w', last_event_at: null, created_at: undefined }),
      row({ id: 'with-time', cwd: 'C:/w', created_at: '2026-01-01T00:00:00Z' }),
    ]
    const groups = groupSessions(sessions)
    expect(groups[0]!.rows.map((s) => s.id)).toEqual(['with-time', 'no-time'])
  })

  it('groupSessions：组间按组内最新活动倒序；并列时按组键字典序', () => {
    const sessions = [
      row({ id: 'a2', cwd: 'C:/older', last_event_at: '2026-01-01T00:00:00Z' }),
      row({ id: 'b1', cwd: 'C:/newer', last_event_at: '2026-01-05T00:00:00Z' }),
      row({ id: 'a1', cwd: 'C:/older', last_event_at: '2026-01-02T00:00:00Z' }),
    ]
    const groups = groupSessions(sessions)
    expect(groups.map((g) => g.key)).toEqual(['C:/newer', 'C:/older'])
    // 组内也倒序。
    expect(groups[1]!.rows.map((s) => s.id)).toEqual(['a1', 'a2'])
  })

  it('groupSessions：组键带 count/label；输入数组不被改动（不可变约定）', () => {
    const sessions = [
      row({ id: 'x', cwd: 'C:/w', last_event_at: '2026-01-01T00:00:00Z' }),
      row({ id: 'y', cwd: 'C:/w', last_event_at: '2026-01-02T00:00:00Z' }),
    ]
    const snapshot = sessions.map((s) => ({ ...s }))
    const groups = groupSessions(sessions)
    expect(groups[0]!.key).toBe('C:/w')
    expect(groups[0]!.label).toBe('w')
    expect(groups[0]!.rows).toHaveLength(2)
    expect(sessions).toEqual(snapshot)
  })
})
