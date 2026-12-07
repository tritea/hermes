// inboxGroups 单测（票 04）：分组纯逻辑的表驱动用例——多会话交错输入、
// 单会话、时间相同 tie-break、值守卡片归组与降级。不挂载组件。
import { describe, expect, it } from 'vitest'
import { buildInboxGroups } from '@/views/inbox/inboxGroups'
import type { NoticeSession, RequestSummary } from '@/api/schema'
import type { NoticesEntry } from '@/stores/notices'

// requestRow 造一条待处理请求摘要（字段形态对齐 requests store 的输入）。
function requestRow(
  id: string,
  sessionId: string,
  createdAt: string,
  overrides: Partial<RequestSummary['session']> = {},
): RequestSummary {
  return {
    id,
    kind: 'permission',
    status: 'pending',
    tool_name: 'Bash',
    summary: `摘要-${id}`,
    created_at: createdAt,
    session: {
      id: sessionId,
      project_name: 'hermes',
      cwd: `/home/${sessionId}`,
      state: 'waiting',
      title: '',
      short_key: '',
      sub_agent: false,
      ...overrides,
    },
    token: { id: 't1', name: '工作笔记本' },
    wait_until: null,
    seconds_left: 120,
  }
}

// noticeRow 造一条收件箱提醒条目（notices store 的 NoticesEntry 视图）。
function noticeRow(
  id: string,
  sessionId: string,
  createdAt: string,
  overrides: Partial<NoticesEntry> = {},
): NoticesEntry {
  return {
    id,
    kind: 'turn_finished',
    title: '一轮结束',
    body: '',
    readAt: null,
    createdAt,
    sessionId,
    session: null,
    holdEndedAt: null,
    seq: -1,
    ...overrides,
  }
}

// noticeSessionBlock 造提醒携带的会话摘要块；exists=false 表示会话行已
// 被到期清理（spec 9：块里只带 id）。
function noticeSessionBlock(id: string, overrides: Partial<NoticeSession> = {}): NoticeSession {
  return {
    id,
    display_name: '重构收件箱',
    short_key: 'c3d4',
    sub_agent: false,
    exists: true,
    ...overrides,
  }
}

// freshIso 造“几分钟前”的提醒时间：值守等待窗口只有 11 分钟（notices/
// hold.ts），超过窗口的提醒不算等待中，fixture 必须用相对当前的时间。
function freshIso(minutesAgo = 0): string {
  return new Date(Date.now() - minutesAgo * 60_000).toISOString()
}

// flatIds 把分组结果压成“组序 × 组内卡片序”的 id 序列，便于断言顺序。
function flatIds(groups: ReturnType<typeof buildInboxGroups>): string[] {
  return groups.flatMap((group) => group.requests.map((r) => r.id))
}

interface GroupCase {
  name: string
  requests: RequestSummary[]
  notices: NoticesEntry[]
  expected: { sessionId: string; requestIds: string[]; stopIds: string[] }[]
}

// 表驱动：组序 = 组内最新条目时间倒序；组内请求创建时间倒序、值守在后；
// 时间相同的 tie-break 按 id 升序，与输入顺序无关。
const groupCases: GroupCase[] = [
  {
    name: '多会话交错输入：组按组内最新时间倒序，组内请求按创建时间倒序',
    requests: [
      requestRow('r-b2', 's-b', '2026-01-01T00:05:00Z'),
      requestRow('r-a1', 's-a', '2026-01-01T00:12:00Z'),
      requestRow('r-b1', 's-b', '2026-01-01T00:10:00Z'),
    ],
    notices: [],
    expected: [
      { sessionId: 's-a', requestIds: ['r-a1'], stopIds: [] },
      { sessionId: 's-b', requestIds: ['r-b1', 'r-b2'], stopIds: [] },
    ],
  },
  {
    name: '单会话多条请求：仍只有一个组，组内倒序',
    requests: [
      requestRow('r-1', 's-1', '2026-01-01T00:05:00Z'),
      requestRow('r-2', 's-1', '2026-01-01T00:12:00Z'),
    ],
    notices: [],
    expected: [{ sessionId: 's-1', requestIds: ['r-2', 'r-1'], stopIds: [] }],
  },
  {
    name: '时间相同 tie-break：组内同时间请求按 id 升序，两组同最新时间按会话 id 升序',
    requests: [
      requestRow('r-x2', 's-x', '2026-01-01T00:10:00Z'),
      requestRow('r-x1', 's-x', '2026-01-01T00:10:00Z'),
      requestRow('r-w1', 's-w', '2026-01-01T00:10:00Z'),
    ],
    notices: [],
    expected: [
      { sessionId: 's-w', requestIds: ['r-w1'], stopIds: [] },
      { sessionId: 's-x', requestIds: ['r-x1', 'r-x2'], stopIds: [] },
    ],
  },
  {
    name: '值守卡片归入其会话组且排在请求之后；组序把更新的值守组排前',
    requests: [
      requestRow('r-a1', 's-a', '2026-01-01T00:12:00Z'),
      requestRow('r-b1', 's-b', '2026-01-01T00:10:00Z'),
    ],
    notices: [
      noticeRow('n-b', 's-b', freshIso(1), { session: noticeSessionBlock('s-b') }),
    ],
    expected: [
      { sessionId: 's-b', requestIds: ['r-b1'], stopIds: ['n-b'] },
      { sessionId: 's-a', requestIds: ['r-a1'], stopIds: [] },
    ],
  },
  {
    name: '等待已结束或没有会话的提醒不进组；值守时间计入组内最新时间',
    requests: [requestRow('r-1', 's-1', '2026-01-01T00:12:00Z')],
    notices: [
      noticeRow('n-ended', 's-1', freshIso(2), { holdEndedAt: freshIso(1) }),
      noticeRow('n-nosession', '', freshIso(1)),
      noticeRow('n-open', 's-1', freshIso(0)),
    ],
    expected: [{ sessionId: 's-1', requestIds: ['r-1'], stopIds: ['n-open'] }],
  },
]

describe('buildInboxGroups 分组与排序（票 04，spec 4.2）', () => {
  it.each(groupCases)('$name', ({ requests, notices, expected }) => {
    const groups = buildInboxGroups(requests, notices)
    expect(groups.map((group) => ({
      sessionId: group.session.id,
      requestIds: group.requests.map((r) => r.id),
      stopIds: group.stopPending.map((n) => n.id),
    }))).toEqual(expected)
  })

  it('输入数组不被改动（不可变）：分组后原请求与提醒顺序原样', () => {
    const requests = [
      requestRow('r-2', 's-1', '2026-01-01T00:05:00Z'),
      requestRow('r-1', 's-1', '2026-01-01T00:12:00Z'),
    ]
    const notices = [noticeRow('n-1', 's-1', '2026-01-02T00:00:00Z')]
    buildInboxGroups(requests, notices)
    expect(requests.map((r) => r.id)).toEqual(['r-2', 'r-1'])
    expect(notices.map((n) => n.id)).toEqual(['n-1'])
  })

  it('组头聚合信息：请求块 title 优先、短标识与子代理标记透传', () => {
    const groups = buildInboxGroups(
      [requestRow('r-1', 's-1', '2026-01-01T00:00:00Z', { title: '重构收件箱', short_key: 'c3d4' })],
      [],
    )
    expect(groups).toHaveLength(1)
    expect(groups[0]?.session).toEqual({
      id: 's-1',
      displayName: '重构收件箱',
      shortKey: 'c3d4',
      subAgent: false,
      state: 'waiting',
      exists: true,
    })
  })

  it('展示名回退项目名；子代理行独立成组（spec 8.2）', () => {
    const groups = buildInboxGroups([
      requestRow('r-main', 's-main', '2026-01-01T00:12:00Z', { short_key: 'c3d4' }),
      requestRow('r-sub', 's-sub', '2026-01-01T00:10:00Z', { short_key: '9z8y', sub_agent: true }),
    ], [])
    expect(groups.map((g) => g.session.id)).toEqual(['s-main', 's-sub'])
    expect(groups[0]?.session.displayName).toBe('hermes')
    expect(groups[1]?.session.subAgent).toBe(true)
  })

  it('只有值守卡片的会话也成组；块缺失或 exists=false 时会话按已清理降级', () => {
    const groups = buildInboxGroups([], [
      noticeRow('n-a', 's-a', freshIso(1), { session: noticeSessionBlock('s-a') }),
      noticeRow('n-b', 's-b', freshIso(2), {
        session: noticeSessionBlock('s-b', { exists: false, display_name: '', short_key: '' }),
      }),
      noticeRow('n-c', 's-c', freshIso(3)),
    ])
    expect(groups.map((g) => g.session.id)).toEqual(['s-a', 's-b', 's-c'])
    expect(groups[0]?.session.displayName).toBe('重构收件箱')
    expect(groups[1]?.session.exists).toBe(false)
    expect(groups[2]?.session.exists).toBe(false)
    // 没有请求块的组不带 state：组头状态徽标整块隐藏。
    expect(groups[0]?.session.state).toBe('')
  })
})
