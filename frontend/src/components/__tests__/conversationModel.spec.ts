// 票 68：统一对话的前端纯模型（规划 §3 C1.3 与 §1 第 3、4 条）——
// 状态词四种与离线说明、四种输入框形态、行视图的三个布尔值（active /
// cancellable / onComputer）、按 conversation_id 的合并去重与电脑行。
// 全部纯函数，输入数组与对象不被改动。
import { describe, expect, it } from 'vitest'
import type { Conversation } from '@/api/conversationSchema'
import type { ResumableSession, SessionDetail } from '@/api/schema'
import type { SidebarRowView } from '@/components/chatSidebarModel'
import {
  composerModeOf,
  conversationRowView,
  driverLabelKey,
  mergeConversationRows,
} from '@/components/conversationModel'
import { localeMessages } from '@/i18n'
import { formatDate } from '@/utils/format'

function t(key: string, params?: Record<string, unknown>): string {
  return params === undefined ? key : `${key}:${JSON.stringify(params)}`
}

function conversation(overrides: Partial<Conversation> = {}): Conversation {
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
    local_session_id: 'local-1',
    view_only: false,
    state: 'running',
    pending_requests: 0,
    driver: {
      state: 'web_running',
      agent_online: true,
      updated_at: '2026-01-02T00:30:00Z',
    },
    created_at: '2026-01-01T00:00:00Z',
    agent_id: 'ag-1',
    row_ids: ['web-1', 'local-1'],
    ...overrides,
  }
}

function resumable(overrides: Partial<ResumableSession> = {}): ResumableSession {
  return {
    session_id: 'uuid-1',
    display_name: '',
    summary: '电脑上的第一句话',
    created_at: '2026-01-02T00:00:00Z',
    interactive: false,
    folder: '/x/hermes',
    conversation_id: null,
    ...overrides,
  }
}

function detailOf(conv: Conversation | null): Pick<SessionDetail, 'conversation'> {
  return { conversation: conv }
}

describe('driverLabelKey（状态词四种 + 离线说明）', () => {
  it('四种驱动状态各自映射到 chatConversation.state.* 文案键', () => {
    expect(driverLabelKey('local_running', true)).toBe('chatConversation.state.localRunning')
    expect(driverLabelKey('local_waiting', true)).toBe('chatConversation.state.localWaiting')
    expect(driverLabelKey('web_running', true)).toBe('chatConversation.state.webRunning')
    expect(driverLabelKey('none', true)).toBe('chatConversation.state.none')
  })

  // 规划 §1 第 3 条：本机行状态与代理无关，离线时电脑上的状态词照常；
  // 代理离线时网页行已被标 ended，不会出现 web_running（防御性回退到
  // “没在跑”）。离线说明另有 stateOfflineNote 键（§5.8 状态词不变）。
  it('离线时电脑上的状态词不变；不可能的 web_running 回退“没在跑”', () => {
    expect(driverLabelKey('local_running', false)).toBe('chatConversation.state.localRunning')
    expect(driverLabelKey('local_waiting', false)).toBe('chatConversation.state.localWaiting')
    expect(driverLabelKey('none', false)).toBe('chatConversation.state.none')
    expect(driverLabelKey('web_running', false)).toBe('chatConversation.state.none')
  })

  it('离线说明与全部状态词在中英两套文案里都有值（票 73 删了输入形态占位/按钮文案）', () => {
    const keys = [
      'stateOfflineNote',
      'continueOnComputer',
      'continueOnComputerDone',
      'fork',
      'noAgent',
      'onlyComputer',
    ]
    const stateKeys = ['localRunning', 'localWaiting', 'webRunning', 'none'] as const
    const routeKeys = ['webDirect', 'webResume'] as const
    for (const locale of ['zh-CN', 'en-US'] as const) {
      const words = localeMessages[locale]!.chatConversation as unknown as Record<string, string> & {
        state: Record<string, string>
        route: Record<string, string>
      }
      expect(words, locale).toBeDefined()
      for (const key of keys) {
        expect(words[key], `${locale}: ${key}`).toBeTruthy()
      }
      for (const key of stateKeys) {
        expect(words.state[key], `${locale}: state.${key}`).toBeTruthy()
      }
      for (const key of routeKeys) {
        expect(words.route[key], `${locale}: route.${key}`).toBeTruthy()
      }
    }
    const zh = localeMessages['zh-CN']!.chatConversation as unknown as Record<string, string> & {
      state: Record<string, string>
      route: Record<string, string>
    }
    expect(zh.state.localRunning).toBe('电脑上在跑')
    expect(zh.state.localWaiting).toBe('电脑上在等你回话')
    expect(zh.state.webRunning).toBe('网页上在跑')
    expect(zh.state.none).toBe('没在跑')
    expect(zh.continueOnWeb).toBeUndefined()
    expect(zh.continueOnWebPlaceholder).toBeUndefined()
    expect(zh.route.webDirect).toBe('网页这边正在跑，已发过去')
    expect(zh.route.webResume).toBe('网页这边接着跑了')
    expect(zh.continueOnComputer).toBe('在电脑上继续')
    expect(zh.fork).toBe('复制一份继续')
    expect(zh.onlyComputer).toBe('只在电脑上')
  })
})

describe('composerModeOf（四种输入框形态）', () => {
  const state = (driver: Conversation['driver']['state'], extra: Partial<Conversation> = {}): Conversation =>
    conversation({
      driver: { state: driver, agent_online: true, updated_at: '2026-01-02T00:30:00Z' },
      ...extra,
    })

  it('电脑上在跑 / 在等你回话 → 留话（interject）', () => {
    expect(composerModeOf(detailOf(state('local_running')))).toBe('interject')
    expect(composerModeOf(detailOf(state('local_waiting')))).toBe('interject')
  })

  it('网页上在跑 → 直接发（send）', () => {
    expect(composerModeOf(detailOf(state('web_running')))).toBe('send')
  })

  it('没在跑且有网页行 → 在网页上继续（continue_web）', () => {
    expect(composerModeOf(detailOf(state('none')))).toBe('continue_web')
  })

  it('没在跑且没有网页行但目录有归属助手 → 在网页上继续（先建跟随行）', () => {
    const conv = state('none', { web_session_id: null, agent_id: 'ag-1' })
    expect(composerModeOf(detailOf(conv))).toBe('continue_web')
  })

  it('没在跑、没有网页行也没有可用助手 → none（显示 noAgent）', () => {
    const conv = state('none', { web_session_id: null, agent_id: null })
    expect(composerModeOf(detailOf(conv))).toBe('none')
  })

  it('没有 conversation 块（旧服务端）→ none', () => {
    expect(composerModeOf(detailOf(null))).toBe('none')
    expect(composerModeOf({})).toBe('none')
  })
})

describe('conversationRowView（行视图的 active / cancellable / onComputer）', () => {
  const now = new Date('2026-01-02T01:00:00Z')

  it('active 看 driver.state，cancellable 只看 web_running', () => {
    const local = conversationRowView(
      conversation({ driver: { state: 'local_running', agent_online: true, updated_at: '2026-01-02T00:30:00Z' } }),
      undefined,
      now,
      t,
    )
    expect(local.active).toBe(true)
    expect(local.cancellable).toBe(false)

    const waiting = conversationRowView(
      conversation({ driver: { state: 'local_waiting', agent_online: true, updated_at: '2026-01-02T00:30:00Z' } }),
      undefined,
      now,
      t,
    )
    expect(waiting.active).toBe(true)
    expect(waiting.cancellable).toBe(false)

    const web = conversationRowView(
      conversation({ driver: { state: 'web_running', agent_online: true, updated_at: '2026-01-02T00:30:00Z' } }),
      undefined,
      now,
      t,
    )
    expect(web.active).toBe(true)
    expect(web.cancellable, '只有网页这边在跑的行有停止键').toBe(true)

    const none = conversationRowView(
      conversation({ driver: { state: 'none', agent_online: true, updated_at: '2026-01-02T00:30:00Z' } }),
      undefined,
      now,
      t,
    )
    expect(none.active).toBe(false)
    expect(none.cancellable).toBe(false)
  })

  it('onComputer 看是否匹配到扫描条目；匹配时摘要回填标题，未匹配回退未命名', () => {
    const matched = resumable({ conversation_id: 'conv-1' })
    const withMatch = conversationRowView(conversation({ title: '' }), matched, now, t)
    expect(withMatch.kind).toBe('known')
    expect(withMatch.id).toBe('conv-1')
    expect(withMatch.onComputer).toBe(true)
    expect(withMatch.resumable?.session_id).toBe('uuid-1')
    expect(withMatch.title).toBe('电脑上的第一句话')

    const withoutMatch = conversationRowView(conversation({ title: '' }), undefined, now, t)
    expect(withoutMatch.onComputer).toBe(false)
    expect(withoutMatch.title).toBe('agentPanel.untitledSession')

    const titled = conversationRowView(conversation({ title: '自定义标题' }), matched, now, t)
    expect(titled.title).toBe('自定义标题')
  })

  it('行视图带上 agent_online（不写死在组件里），跟随 driver.agent_online', () => {
    const online = conversationRowView(
      conversation({ driver: { state: 'web_running', agent_online: true, updated_at: '2026-01-02T00:30:00Z' } }),
      undefined,
      now,
      t,
    )
    const offline = conversationRowView(
      conversation({ driver: { state: 'web_running', agent_online: false, updated_at: '2026-01-02T00:30:00Z' } }),
      undefined,
      now,
      t,
    )
    expect(online.agentOnline).toBe(true)
    expect(offline.agentOnline).toBe(false)
  })

  it('时间取 driver.updated_at；state 取规范行状态；driver 字段带驱动状态', () => {
    const row = conversationRowView(
      conversation({
        state: 'idle',
        driver: { state: 'none', agent_online: true, updated_at: '2026-01-02T00:30:00Z' },
      }),
      undefined,
      now,
      t,
    )
    expect(row.state).toBe('idle')
    expect(row.time).toBe('time.minutesAgo:{"n":30}')
    expect(row.timeTitle).toBe(formatDate('2026-01-02T00:30:00Z'))
    expect((row as SidebarRowView & { driver?: string }).driver).toBe('none')
  })
})

describe('mergeConversationRows（按 conversation_id 合并去重与电脑行）', () => {
  const now = new Date('2026-01-02T01:00:00Z')

  it('扫描条目按 conversation_id 并到对应行上，没有 conversation_id 的成电脑行', () => {
    const rows = [
      conversation({ id: 'conv-1', session_key: 'key-1', title: '' }),
      conversation({ id: 'conv-2', session_key: 'key-2', title: '第二条' }),
    ]
    const page = [
      resumable({ session_id: 'key-1', conversation_id: 'conv-1', summary: '第一句' }),
      resumable({ session_id: 'uuid-only', conversation_id: null, summary: '只在电脑上', created_at: '2026-01-02T00:10:00Z' }),
    ]
    const merged = mergeConversationRows(rows, page, now, t)
    expect(merged).toHaveLength(3)
    expect(merged.map((r) => r.kind)).toEqual(['known', 'known', 'computer'])
    expect(merged[0]!.id).toBe('conv-1')
    expect(merged[0]!.onComputer).toBe(true)
    expect(merged[0]!.title).toBe('第一句')
    expect(merged[1]!.id).toBe('conv-2')
    expect(merged[1]!.onComputer).toBe(false)
    expect(merged[1]!.resumable).toBeNull()
    expect(merged[2]!.onlyComputer).toBe(true)
    expect(merged[2]!.id).toBe('uuid-only')
    expect(merged[2]!.onComputer).toBe(false)
    expect(merged[2]!.cancellable).toBe(false)
    expect(merged[2]!.active).toBe(false)
  })

  it('扫描条目的 conversation_id 不在本页行里时不成电脑行（不重复冒充只在电脑上）', () => {
    const rows = [conversation({ id: 'conv-1', title: '' })]
    const page = [
      resumable({ session_id: 'other-key', conversation_id: 'conv-other' }),
      resumable({ session_id: 'key-1', conversation_id: 'conv-1', summary: '摘要' }),
    ]
    const merged = mergeConversationRows(rows, page, now, t)
    expect(merged).toHaveLength(1)
    expect(merged[0]!.onComputer).toBe(true)
    expect(merged[0]!.title).toBe('摘要')
  })

  it('电脑行按创建时间倒序排在后；已知行保持传入顺序（服务端已按 updated_at 排序）', () => {
    const rows = [
      conversation({ id: 'conv-b', title: 'B' }),
      conversation({ id: 'conv-a', title: 'A' }),
    ]
    const page = [
      resumable({ session_id: 'older', conversation_id: null, created_at: '2026-01-01T00:00:00Z' }),
      resumable({ session_id: 'newer', conversation_id: null, created_at: '2026-01-03T00:00:00Z' }),
    ]
    const merged = mergeConversationRows(rows, page, now, t)
    expect(merged.map((r) => r.id)).toEqual(['conv-b', 'conv-a', 'newer', 'older'])
  })

  it('同一 conversation_id 的扫描条目去重（只并一次）；同名标题整表标短标识', () => {
    const rows = [
      conversation({ id: 'conv-1', title: '同名', short_key: 'aaaa' }),
      conversation({ id: 'conv-2', title: '同名', short_key: 'bbbb' }),
      conversation({ id: 'conv-3', title: '唯一', short_key: 'cccc' }),
    ]
    const page = [resumable({ session_id: 'k1', conversation_id: 'conv-1' }), resumable({ session_id: 'k2', conversation_id: 'conv-1' })]
    const merged = mergeConversationRows(rows, page, now, t)
    expect(merged).toHaveLength(3)
    expect(merged.filter((r) => r.title === '同名').every((r) => r.showKey)).toBe(true)
    expect(merged.find((r) => r.title === '唯一')!.showKey).toBe(false)
  })

  it('不就地改动传入的会话与扫描条目', () => {
    const rows = [conversation({ id: 'conv-1', title: '' })]
    const page = [resumable({ conversation_id: 'conv-1', summary: '摘要' })]
    const rowsBefore = JSON.parse(JSON.stringify(rows)) as unknown
    const pageBefore = JSON.parse(JSON.stringify(page)) as unknown
    mergeConversationRows(rows, page, now, t)
    expect(rows).toEqual(rowsBefore)
    expect(page).toEqual(pageBefore)
  })
})
// —— 票 72：侧栏对话行的名字优先级：显式标题 → last_prompt → 第一句话
// 摘要 → 未命名对话；只在电脑上的条目没有 last_prompt，仍用扫描摘要。 ——
describe('conversationTitle 名字优先级（票 72）', () => {
  const now = new Date('2026-01-02T01:00:00Z')
  const cases: Array<{
    name: string
    title: string
    lastPrompt: string
    summary: string
    want: string
  }> = [
    { name: '标题优先于 last_prompt 与摘要', title: '显式标题', lastPrompt: '最后一条提问', summary: '第一句话摘要', want: '显式标题' },
    { name: '无标题时 last_prompt 优先于摘要', title: '', lastPrompt: '最后一条提问', summary: '第一句话摘要', want: '最后一条提问' },
    { name: '标题与 last_prompt 都空时回退扫描摘要', title: '', lastPrompt: '', summary: '第一句话摘要', want: '第一句话摘要' },
    { name: '三者都空时回退未命名对话', title: '', lastPrompt: '', summary: '', want: 'agentPanel.untitledSession' },
  ]
  it.each(cases)('$name', ({ title, lastPrompt, summary, want }) => {
    const matched = summary === '' ? undefined : resumable({ conversation_id: 'conv-1', summary })
    const row = conversationRowView(conversation({ title, last_prompt: lastPrompt }), matched, now, t)
    expect(row.title).toBe(want)
  })

  it('只在电脑上的条目没有 last_prompt：标题仍是扫描摘要', () => {
    const merged = mergeConversationRows([], [resumable({ conversation_id: null, summary: '电脑上的第一句话' })], now, t)
    expect(merged[0]!.onlyComputer).toBe(true)
    expect(merged[0]!.title).toBe('电脑上的第一句话')
  })
})
