// 工作台的实时事件收敛用例（票 35 服务端主动结束；票 09/决策 15 等待审批
// 徽标与 request 事件。票 55 起从 ChatWorkspaceView.spec 拆出——覆盖不变，
// 共享造数在 test-utils/chatWorkspaceHarness）。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ChatWorkspaceView from '@/views/ChatWorkspaceView.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { dispatchEvent } from '@/realtime/wiring'
import { ApiError } from '@/api/client'
import { StreamEventType } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import {
  agentMessageEvent,
  agentSessionEndedEvent,
  detailRow,
  flush,
  mountWorkspace,
  proxyRow,
  sessionRow,
  stubWide,
} from '@/test-utils/chatWorkspaceHarness'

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

// sidebarListCalls 只数侧栏自己的列表拉取（不带 state 的调用）：票 60 起
// 置顶组按 state 各取一次打开着的对话，不该混进侧栏刷新的计数。
function sidebarListCalls(): number {
  return listClaudeSessions.mock.calls.filter((call) => call[0]?.state === undefined).length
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
  routeParams.value = { id: 'sess-a' }
  routeQuery.value = { agent: 'agent-1' }
  for (const fn of [listClaudeSessions, getClaudeSession, listSessionMessages, sendSessionMessage, getSettings, listRequestsHistory, getRequestDetail, submitDecision, listAgentProxies, resumeAgentSession, listAgentFolders, listResumableSessions, listAgentDirs, stopAllAgentSessions]) {
    fn.mockReset()
  }
  pushMock.mockReset()
  replaceMock.mockReset()
  showToastMock.mockReset()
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
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('正在工作')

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
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('正在工作')
  })

  it('其它会话的 request 事件不触发徽标与刷新', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()
    const detailCalls = getClaudeSession.mock.calls.length
    const listCalls = listClaudeSessions.mock.calls.length

    dispatchEvent(permEvent(StreamEventType.RequestCreated, 10, 'other-sess'))
    dispatchEvent(permEvent(StreamEventType.RequestUpdated, 11, 'other-sess'))
    await flush()

    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('正在工作')
    expect(getClaudeSession.mock.calls.length).toBe(detailCalls)
    expect(listClaudeSessions.mock.calls.length).toBe(listCalls)
  })

  it('载荷不合规的 request 事件被忽略（不让坏载荷触发刷新）', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()
    const detailCalls = getClaudeSession.mock.calls.length

    dispatchEvent({ seq: 12, type: StreamEventType.RequestCreated, ref_id: 'req-x', payload: { broken: true }, created_at: '2026-01-02T00:10:00Z' })
    await flush()

    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('正在工作')
    expect(getClaudeSession.mock.calls.length).toBe(detailCalls)
  })
})


// —— 服务端主动结束的事件收敛（票 35）：代理断线把行标 ended 后服务端逐
// 行发布 agent.session_ended，工作台据此静默重拉详情与列表——离线结束后
// 不再有任何轮次信号，这是打开中页面收敛“已结束”的唯一途径。 ---

describe('服务端主动结束的事件收敛（票 35）', () => {
  it('本会话 agent.session_ended 到达：详情与列表静默重拉，徽标收敛“已结束”，不 toast', async () => {
    stubWide(true)
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'running' }))
    const wrapper = mountWorkspace()
    await flush()
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('正在工作')

    // 代理断线：服务端标 ended 并发布事件，此刻详情已是 ended。
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'ended' }))
    dispatchEvent(agentSessionEndedEvent('sess-a', 6))
    await flush()

    expect(getClaudeSession).toHaveBeenLastCalledWith('sess-a')
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('已结束')
    expect(sidebarListCalls()).toBe(2)
    // 不是拒绝语义：只走静默重拉，不弹提示。
    expect(showToastMock).not.toHaveBeenCalled()
  })

  it('其它会话的 agent.session_ended 不触发本工作台刷新', async () => {
    stubWide(true)
    mountWorkspace()
    await flush()
    const detailCalls = getClaudeSession.mock.calls.length
    const listCalls = listClaudeSessions.mock.calls.length

    dispatchEvent(agentSessionEndedEvent('other-sess', 7))
    await flush()

    expect(getClaudeSession.mock.calls.length).toBe(detailCalls)
    expect(listClaudeSessions.mock.calls.length).toBe(listCalls)
    expect(showToastMock).not.toHaveBeenCalled()
  })
})

