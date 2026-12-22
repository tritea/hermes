// 工作台的实时事件收敛用例（票 35 服务端主动结束；票 09/决策 15 等待审批
// 徽标与 request 事件。票 55 起从 ChatWorkspaceView.spec 拆出——覆盖不变，
// 共享造数在 test-utils/chatWorkspaceHarness）。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ChatWorkspaceView from '@/views/ChatWorkspaceView.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { resetOpenGroupCache } from '@/components/useChatOpenGroup'
import { dispatchEvent } from '@/realtime/wiring'
import { useRealtimeStore } from '@/stores/realtime'
import { ApiError } from '@/api/client'
import { StreamEventType } from '@/api/schema'
import type { SessionDetail, StreamEvent } from '@/api/schema'
import type { Conversation } from '@/api/conversationSchema'
import * as endpoints from '@/api/endpoints'
import { listConversations } from '@/api/agentConversations'
import {
  agentMessageEvent,
  agentSessionEndedEvent,
  detailRow as baseDetailRow,
  flush,
  mountWorkspace,
  proxyRow,
  sessionRow,
  stubWide,
} from '@/test-utils/chatWorkspaceHarness'

function conversationFor(detail: SessionDetail, overrides: Partial<Conversation> = {}): Conversation {
  return {
    id: detail.id,
    session_key: detail.session_key ?? '',
    cwd: detail.cwd ?? '',
    project_name: '',
    title: '',
    display_name: detail.display_name,
    last_prompt: '',
    short_key: detail.short_key,
    sub_agent: detail.sub_agent,
    web_session_id: detail.id,
    local_session_id: null,
    view_only: false,
    state: detail.state ?? 'idle',
    pending_requests: 0,
    driver: {
      state: detail.state === 'running' ? 'web_running' : 'none',
      agent_online: true,
      updated_at: '2026-01-02T00:00:00Z',
    },
    created_at: detail.created_at ?? '2026-01-01T00:00:00Z',
    agent_id: 'agent-1',
    row_ids: [detail.id],
    ...overrides,
  }
}

function detailRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  const base = baseDetailRow(overrides)
  if (overrides.conversation !== undefined) return base
  return { ...base, conversation: conversationFor(base) }
}

// sessionUpdatedEvent 造一条 session.updated（票 68 hook 上报：payload 是
// 会话摘要视图，ref_id 是行 ID）。
function sessionUpdatedEvent(rowID: string, seq: number, state = 'running'): StreamEvent {
  return {
    seq,
    type: StreamEventType.SessionUpdated,
    ref_id: rowID,
    payload: {
      id: rowID,
      state,
      display_name: 'hermes',
      short_key: 'c3d4',
      sub_agent: false,
      source: 'hook',
    },
    created_at: '2026-01-02T00:15:00Z',
  }
}

vi.mock('@/api/endpoints', () => ({
  AGENT_PAGE_LIMIT: 50,
  listClaudeSessions: vi.fn(),
  getClaudeSession: vi.fn(),
  listSessionMessages: vi.fn(),
  sendSessionMessage: vi.fn(),
  interruptSession: vi.fn(),
  getSettings: vi.fn(),
  listRequestsHistory: vi.fn(),
  getRequestDetail: vi.fn(),
  submitDecision: vi.fn(),
  listAgentProxies: vi.fn(),
  listAgentFolders: vi.fn(),
  listResumableSessions: vi.fn(),
  listAgentDirs: vi.fn(),
  createAgentSession: vi.fn(),
  resumeAgentSession: vi.fn(),
  stopAllAgentSessions: vi.fn(),
}))
vi.mock('@/api/agentConversations', () => ({ listConversations: vi.fn() }))

// vant 只替身 showToast 与 showConfirmDialog（jsdom 里两者都异步挂载，节点
// 断言不稳；后者是接管确认弹窗）：组件全量照旧装配。
const showToastMock = vi.hoisted(() => vi.fn())
const showConfirmDialogMock = vi.hoisted(() => vi.fn())

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock, showConfirmDialog: showConfirmDialogMock }
})

// routeParams/routeQuery 用 Vue ref 做可换壳：视图在 computed 里读路由
//（依赖收集），用例换值即模拟“导航完成”。
const routeParams = ref<Record<string, unknown>>({ id: 'sess-a' })
const routeQuery = ref<Record<string, unknown>>({ agent: 'agent-1' })

const { pushMock, replaceMock } = vi.hoisted(() => ({ pushMock: vi.fn(), replaceMock: vi.fn() }))

vi.mock('vue-router', () => ({
  useRoute: () => ({
    get params() {
      return routeParams.value
    },
    get query() {
      return routeQuery.value
    },
  }),
  useRouter: () => ({ push: pushMock, replace: replaceMock }),
}))

const listClaudeSessions = vi.mocked(endpoints.listClaudeSessions)
const listConversationsMock = vi.mocked(listConversations)

// sidebarListCalls 只数侧栏自己的列表拉取（票 68：每助手首屏 / 刷新一次
// listConversations({agent_id, limit:50})）：置顶组（open:1）与目录分页
// （folder）的查询不混进来。
function sidebarListCalls(): number {
  return listConversationsMock.mock.calls.filter(
    (call) => call[0]?.folder === undefined && call[0]?.open === undefined && call[0]?.limit === 50,
  ).length
}
const getClaudeSession = vi.mocked(endpoints.getClaudeSession)
const listSessionMessages = vi.mocked(endpoints.listSessionMessages)
const sendSessionMessage = vi.mocked(endpoints.sendSessionMessage)
const getSettings = vi.mocked(endpoints.getSettings)
const listRequestsHistory = vi.mocked(endpoints.listRequestsHistory)
const getRequestDetail = vi.mocked(endpoints.getRequestDetail)
const submitDecision = vi.mocked(endpoints.submitDecision)
const listAgentProxies = vi.mocked(endpoints.listAgentProxies)
const resumeAgentSession = vi.mocked(endpoints.resumeAgentSession)
const listAgentFolders = vi.mocked(endpoints.listAgentFolders)
const listResumableSessions = vi.mocked(endpoints.listResumableSessions)
const listAgentDirs = vi.mocked(endpoints.listAgentDirs)
const stopAllAgentSessions = vi.mocked(endpoints.stopAllAgentSessions)

enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  resetChatSidebarCache()
  resetOpenGroupCache()
  routeParams.value = { id: 'sess-a' }
  routeQuery.value = { agent: 'agent-1' }
  for (const fn of [listClaudeSessions, getClaudeSession, listSessionMessages, sendSessionMessage, getSettings, listRequestsHistory, getRequestDetail, submitDecision, listAgentProxies, resumeAgentSession, listAgentFolders, listResumableSessions, listAgentDirs, stopAllAgentSessions]) {
    fn.mockReset()
  }
  pushMock.mockReset()
  replaceMock.mockReset()
  showToastMock.mockReset()
  listConversationsMock.mockReset()
  listConversationsMock.mockResolvedValue({ items: [], total: 0, page: 1, limit: 50 })
  // 缺省回包与会主 spec 同一张表：关心的用例各自覆盖。
  listClaudeSessions.mockResolvedValue([sessionRow()])
  getClaudeSession.mockImplementation(async (id: string) => detailRow({ id }))
  listSessionMessages.mockResolvedValue({ messages: [], has_more: false })
  getSettings.mockResolvedValue({ instruction_templates: [], deny_on_timeout: true } as never)
  listRequestsHistory.mockResolvedValue({ items: [], total: 0 })
  getRequestDetail.mockRejectedValue(new Error('no detail in this test'))
  submitDecision.mockResolvedValue({ status: 'approved', response_status: 'sent' })
  listAgentProxies.mockResolvedValue([proxyRow()])
  resumeAgentSession.mockResolvedValue({ claude_session_id: 'sess-forked' })
  listAgentFolders.mockResolvedValue([])
  listResumableSessions.mockResolvedValue({ items: [], total: 0, offset: 0, limit: 50 })
  listAgentDirs.mockResolvedValue({ items: [], total: 0, offset: 0, limit: 50 })
  stopAllAgentSessions.mockResolvedValue({ stopped: 0 })
})

afterEach(() => {
  vi.unstubAllGlobals()
})


// —— remote-agent 票 09 / spec 决策 15：等待审批徽标与 request 事件收敛 ——
//
// 红灯记录（BDD）：实现前 request.created/updated 不在工作台的刷新触发
// 清单里、徽标也只看会话状态——本节用例全部红灯（徽标仍是“进行中”、
// 详情快照不刷新）。

// permEvent 造一条 request.created/request.updated 事件（载荷是请求摘要
// 视图，session 块指向会话行 ID，与 GET /requests 列表条目同形）。
function permEvent(type: (typeof StreamEventType)[keyof typeof StreamEventType], seq: number, sessionID = 'sess-a', status = 'pending'): StreamEvent {
  return {
    seq,
    type,
    ref_id: 'req-9',
    payload: {
      id: 'req-9',
      kind: 'permission',
      status,
      tool_name: 'Bash',
      summary: 'command=npm test',
      created_at: '2026-01-02T00:10:00Z',
      session: { id: sessionID, project_name: 'hermes', cwd: '/w', state: 'running', title: '', short_key: 'c3d4', sub_agent: false },
      token: { id: 'tok-1', name: 'proxy' },
      wait_until: '2026-01-02T00:12:00Z',
      seconds_left: 120,
    },
    created_at: '2026-01-02T00:10:00Z',
  }
}

describe('等待审批徽标与 request 事件收敛（票 09）', () => {
  it('本会话 request.created 到达：头部徽标变“等待审批”（优先于 running），详情与列表静默刷新', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('网页上在跑')

    dispatchEvent(permEvent(StreamEventType.RequestCreated, 10))
    await flush()

    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('等待审批')
    // request 事件也触发详情+列表刷新（决策 15：快照随事件收敛）。
    expect(getClaudeSession).toHaveBeenLastCalledWith('sess-a')
    expect(sidebarListCalls()).toBe(2)
    // 面板不重挂（静默刷新）。
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(true)
  })

  it('决策落库（request.updated 非 pending）：徽标回落到会话状态', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()
    dispatchEvent(permEvent(StreamEventType.RequestCreated, 10))
    await flush()
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('等待审批')

    dispatchEvent(permEvent(StreamEventType.RequestUpdated, 11, 'sess-a', 'approved'))
    await flush()
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('网页上在跑')
  })

  it('其它会话的 request 事件不触发徽标与刷新', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()
    const detailCalls = getClaudeSession.mock.calls.length
    const listCalls = listConversationsMock.mock.calls.length

    dispatchEvent(permEvent(StreamEventType.RequestCreated, 10, 'other-sess'))
    dispatchEvent(permEvent(StreamEventType.RequestUpdated, 11, 'other-sess'))
    await flush()

    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('网页上在跑')
    expect(getClaudeSession.mock.calls.length).toBe(detailCalls)
    expect(listConversationsMock.mock.calls.length).toBe(listCalls)
  })

  it('载荷不合规的 request 事件被忽略（不让坏载荷触发刷新）', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()
    const detailCalls = getClaudeSession.mock.calls.length

    dispatchEvent({ seq: 12, type: StreamEventType.RequestCreated, ref_id: 'req-x', payload: { broken: true }, created_at: '2026-01-02T00:10:00Z' })
    await flush()

    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('网页上在跑')
    expect(getClaudeSession.mock.calls.length).toBe(detailCalls)
  })
})


// —— 服务端主动结束的事件收敛（票 35）：代理断线把行标 ended 后服务端逐
// 行发布 agent.session_ended，工作台据此静默重拉详情与列表——离线结束后
// 不再有任何轮次信号，这是打开中页面收敛“已结束”的唯一途径。 ---

describe('服务端主动结束的事件收敛（票 35）', () => {
  it('本会话 agent.session_ended 到达：详情与列表静默重拉，状态词收敛“没在跑”，不 toast', async () => {
    stubWide(true)
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'running' }))
    const wrapper = mountWorkspace()
    await flush()
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('网页上在跑')

    // 代理断线：服务端标 ended 并发布事件，此刻详情已是 ended。
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'ended' }))
    dispatchEvent(agentSessionEndedEvent('sess-a', 6))
    await flush()

    expect(getClaudeSession).toHaveBeenLastCalledWith('sess-a')
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('没在跑')
    expect(sidebarListCalls()).toBe(2)
    // 不是拒绝语义：只走静默重拉，不弹提示。
    expect(showToastMock).not.toHaveBeenCalled()
  })

  it('其它会话的 agent.session_ended 不触发本工作台刷新', async () => {
    stubWide(true)
    mountWorkspace()
    await flush()
    const detailCalls = getClaudeSession.mock.calls.length
    const listCalls = listConversationsMock.mock.calls.length

    dispatchEvent(agentSessionEndedEvent('other-sess', 7))
    await flush()

    expect(getClaudeSession.mock.calls.length).toBe(detailCalls)
    expect(listConversationsMock.mock.calls.length).toBe(listCalls)
    expect(showToastMock).not.toHaveBeenCalled()
  })

  // 票 68：事件流不改写（仍带成员行 ID），页面按详情 conversation.row_ids
  // 集合匹配：消息 / 审批 / 提醒落在网页行或本机行都算本对话。
  it('按成员行集合匹配事件：网页行与本机行的事件都触发刷新，拒绝 toast 也按集合', async () => {
    stubWide(true)
    routeParams.value = { id: 'local-a' }
    const detail = detailRow({
      id: 'local-a',
      state: 'running',
      source: 'hook',
      conversation: {
        id: 'web-a',
        session_key: '',
        cwd: '',
        project_name: '',
        title: '',
        display_name: 'hermes',
        last_prompt: '',
        short_key: 'c3d4',
        sub_agent: false,
        web_session_id: 'web-a',
        local_session_id: 'local-a',
        view_only: false,
        state: 'running',
        pending_requests: 0,
        driver: { state: 'none', agent_online: true, updated_at: '2026-01-02T00:00:00Z' },
        created_at: '2026-01-01T00:00:00Z',
        agent_id: 'agent-1',
        row_ids: ['web-a', 'local-a'],
      },
    })
    getClaudeSession.mockImplementation(async () => detail)
    const wrapper = mountWorkspace()
    await flush()
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('没在跑')
    const detailCalls = getClaudeSession.mock.calls.length
    const listCalls = sidebarListCalls()

    dispatchEvent(agentMessageEvent('web-a', 20))
    await flush()
    expect(getClaudeSession.mock.calls.length).toBe(detailCalls + 1)
    expect(sidebarListCalls()).toBe(listCalls + 1)

    dispatchEvent(permEvent(StreamEventType.RequestCreated, 21, 'local-a'))
    await flush()
    expect(getClaudeSession.mock.calls.length).toBe(detailCalls + 2)
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('等待审批')

    dispatchEvent({
      seq: 22,
      type: StreamEventType.NoticeCreated,
      ref_id: 'notice-local',
      payload: { kind: 'turn_finished', session: { id: 'local-a', display_name: 'hermes', short_key: 'c3d4', sub_agent: false, exists: true } },
      created_at: '2026-01-02T00:12:00Z',
    })
    await flush()
    expect(getClaudeSession.mock.calls.length).toBe(detailCalls + 3)

    dispatchEvent({
      seq: 23,
      type: StreamEventType.AgentSessionRejected,
      ref_id: 'web-a',
      payload: { claude_session_id: 'local-a', code: 'session_active_locally' },
      created_at: '2026-01-02T00:13:00Z',
    })
    await flush()
    expect(showToastMock).toHaveBeenCalledWith(expect.stringContaining('电脑上的窗口可能还在写这个对话'))

    // agent.message_rejected 也纳入轮次信号集合匹配。
    dispatchEvent({
      seq: 24,
      type: StreamEventType.AgentMessageRejected,
      ref_id: 'web-a',
      payload: { claude_session_id: 'local-a', code: 'session_active_locally' },
      created_at: '2026-01-02T00:14:00Z',
    })
    await flush()
    expect(getClaudeSession.mock.calls.length).toBe(detailCalls + 5)
    expect(showToastMock).toHaveBeenCalledWith(expect.stringContaining('这条消息没能送到'))
  })
})

// —— 票 68：hook 上报的 session.updated 驱动对话页与列表收敛 ——
describe('session.updated 的事件收敛（票 68）', () => {
  it('成员行 session.updated 到达：详情与列表静默重拉，状态词随新详情变化', async () => {
    stubWide(true)
    routeParams.value = { id: 'local-a' }
    const initial = detailRow({
      id: 'local-a',
      state: 'idle',
      source: 'hook',
      conversation: conversationFor(detailRow({ id: 'local-a', source: 'hook', state: 'idle' }), {
        id: 'local-a',
        web_session_id: null,
        local_session_id: 'local-a',
        row_ids: ['local-a'],
        driver: { state: 'none', agent_online: true, updated_at: '2026-01-02T00:00:00Z' },
      }),
    })
    const running = detailRow({
      id: 'local-a',
      state: 'running',
      source: 'hook',
      conversation: conversationFor(detailRow({ id: 'local-a', source: 'hook', state: 'running' }), {
        id: 'local-a',
        web_session_id: null,
        local_session_id: 'local-a',
        row_ids: ['local-a'],
        driver: { state: 'local_running', agent_online: true, updated_at: '2026-01-02T00:15:00Z' },
      }),
    })
    let updated = false
    getClaudeSession.mockImplementation(async () => (updated ? running : initial))
    const wrapper = mountWorkspace()
    await flush()
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('没在跑')
    const detailCalls = getClaudeSession.mock.calls.length
    const listCalls = sidebarListCalls()

    dispatchEvent(sessionUpdatedEvent('local-a', 30))
    updated = true
    await flush()

    expect(getClaudeSession).toHaveBeenLastCalledWith('local-a')
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('电脑上在跑')
    expect(sidebarListCalls()).toBe(listCalls + 1)

    // 其它会话的 session.updated 不触发本工作台刷新。
    const afterOther = getClaudeSession.mock.calls.length
    dispatchEvent(sessionUpdatedEvent('other-sess', 31))
    await flush()
    expect(getClaudeSession.mock.calls.length).toBe(afterOther)
  })

  it('页面首次加载补数据的历史拒绝只补数据，不弹旧提示；新到事件才提示', async () => {
    stubWide(true)
    routeParams.value = { id: 'local-a' }
    const detail = detailRow({
      id: 'local-a',
      state: 'idle',
      source: 'hook',
      conversation: conversationFor(detailRow({ id: 'local-a', source: 'hook', state: 'idle' }), {
        id: 'local-a',
        web_session_id: null,
        local_session_id: 'local-a',
        row_ids: ['local-a'],
        driver: { state: 'none', agent_online: true, updated_at: '2026-01-02T00:00:00Z' },
      }),
    })
    getClaudeSession.mockImplementation(async () => detail)
    const wrapper = mountWorkspace()
    await flush()
    expect(showToastMock).not.toHaveBeenCalled()

    // 长轮询首次从 cursor=0 追平存量：历史拒绝标 replay，只补数据。
    const realtime = useRealtimeStore()
    realtime.apply({
      seq: 100,
      type: StreamEventType.AgentMessageRejected,
      ref_id: 'local-a',
      payload: { claude_session_id: 'local-a', code: 'session_active_locally' },
      created_at: '2026-01-02T00:10:00Z',
    }, true)
    await flush()
    expect(realtime.isReplay(realtime.events[realtime.events.length - 1]!)).toBe(true)
    expect(showToastMock).not.toHaveBeenCalled()

    // 本次加载之后到达的同类事件才弹票 64 的白话提示。
    dispatchEvent({
      seq: 101,
      type: StreamEventType.AgentMessageRejected,
      ref_id: 'local-a',
      payload: { claude_session_id: 'local-a', code: 'session_active_locally' },
      created_at: '2026-01-02T00:16:00Z',
    })
    await flush()
    expect(showToastMock).toHaveBeenCalledWith(expect.stringContaining('这条消息没能送到'))
  })
})

