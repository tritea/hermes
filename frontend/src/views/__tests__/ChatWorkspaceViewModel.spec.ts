// 对话头部的模型芯片（票 58，视图级）：有清单才出现、芯片出现时短编号
// 让位；离线但对话已有取值时保留芯片并禁用；切换在途禁用发送，成功后
// 头部与详情同步、运行中标注“下一轮生效”。端点全部 mock，路由用可换壳
// ref 驱动（与主工作台 spec 同一手法）。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ChatWorkspaceView from '@/views/ChatWorkspaceView.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { resetOpenGroupCache } from '@/components/useChatOpenGroup'
import type { AgentProxy, SessionDetail } from '@/api/schema'
import type { Conversation } from '@/api/conversationSchema'
import * as endpoints from '@/api/endpoints'
import { listConversations } from '@/api/agentConversations'
import {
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
    view_only: detail.view_only === true,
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
  stopSession: vi.fn(),
  switchSessionModel: vi.fn(),
}))
vi.mock('@/api/agentConversations', () => ({ listConversations: vi.fn() }))

const showToastMock = vi.hoisted(() => vi.fn())
const showConfirmDialogMock = vi.hoisted(() => vi.fn())
vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock, showConfirmDialog: showConfirmDialogMock }
})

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
const switchSessionModel = vi.mocked(endpoints.switchSessionModel)
const listConversationsMock = vi.mocked(listConversations)

const MODEL_OFFERS = [
  { id: 'default', label: '默认（当前：claude-sonnet-4-6）' },
  { id: 'sonnet', label: 'claude-sonnet-4-6' },
  { id: 'opus', label: 'claude-opus-4-5' },
]
const EFFORTS = ['low', 'medium', 'high', 'max']

function offeringProxy(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return proxyRow({
    models: MODEL_OFFERS,
    efforts: EFFORTS,
    default_model: 'sonnet',
    default_effort: 'high',
    ...overrides,
  })
}

function deferred<T>(): { promise: Promise<T>; resolve: (value: T) => void } {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((res) => {
    resolve = res
  })
  return { promise, resolve }
}

function bodyFind(selector: string): DOMWrapper<Element> {
  const el = document.body.querySelector(selector)
  if (el === null) throw new Error(`missing in body: ${selector}`)
  return new DOMWrapper(el as Element)
}

function agentDetail(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return detailRow({
    source: 'agent',
    token_name: '工作机',
    state: 'running',
    model: 'sonnet',
    effort: 'high',
    ...overrides,
  })
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  resetChatSidebarCache()
  resetOpenGroupCache()
  listConversationsMock.mockReset()
  listConversationsMock.mockResolvedValue({ items: [], total: 0, page: 1, limit: 50 })
  routeParams.value = { id: 'sess-a' }
  routeQuery.value = { agent: 'agent-1' }
  for (const fn of [
    listClaudeSessions,
    getClaudeSession,
    listSessionMessages,
    sendSessionMessage,
    getSettings,
    listRequestsHistory,
    getRequestDetail,
    submitDecision,
    listAgentProxies,
    resumeAgentSession,
    listAgentFolders,
    listResumableSessions,
    listAgentDirs,
    stopAllAgentSessions,
    switchSessionModel,
  ]) {
    fn.mockReset()
  }
  pushMock.mockReset()
  replaceMock.mockReset()
  showToastMock.mockReset()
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
  switchSessionModel.mockImplementation(async (id: string, input: { model?: string; effort?: string }) =>
    detailRow({ id, model: input.model, effort: input.effort }),
  )
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('ChatWorkspaceView 模型芯片（票 58）', () => {
  it('助手有清单：芯片出现、短编号让位；没有清单保持今天的头部', async () => {
    stubWide(true)
    listAgentProxies.mockResolvedValue([offeringProxy()])
    getClaudeSession.mockImplementation(async (id: string) => agentDetail({ id }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-model-chip"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-model-chip"]').text()).toContain('claude-sonnet-4-6')
    expect(wrapper.find('[data-testid="chat-main-key"]').exists(), '芯片占位，短编号让位').toBe(false)
    expect(wrapper.find('[data-testid="chat-main-state"]').exists()).toBe(true)

    wrapper.unmount()
    listAgentProxies.mockResolvedValue([proxyRow()])
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id }))
    const legacy = mountWorkspace()
    await flush()
    expect(legacy.find('[data-testid="chat-model-chip"]').exists()).toBe(false)
    expect(legacy.find('[data-testid="chat-main-key"]').exists()).toBe(true)
  })

  it('离线但对话已有取值：保留芯片并禁用；离线且无取值/无清单：不渲染', async () => {
    stubWide(true)
    listAgentProxies.mockResolvedValue([offeringProxy({ online: false })])
    getClaudeSession.mockImplementation(async (id: string) => agentDetail({ id }))
    const wrapper = mountWorkspace()
    await flush()
    const chip = wrapper.find('[data-testid="chat-model-chip"]')
    expect(chip.exists()).toBe(true)
    expect(chip.attributes('aria-disabled')).toBe('true')
    await chip.trigger('click')
    expect(showToastMock).toHaveBeenCalledWith('远程助手不在线，暂时不能切换')
    expect(document.body.querySelector('[data-testid="chat-model-dialog"]')).toBeNull()

    wrapper.unmount()
    getClaudeSession.mockImplementation(async (id: string) =>
      agentDetail({ id, model: '', effort: '' }),
    )
    const noChoice = mountWorkspace()
    await flush()
    expect(noChoice.find('[data-testid="chat-model-chip"]').exists()).toBe(false)

    noChoice.unmount()
    listAgentProxies.mockResolvedValue([offeringProxy({ online: false, models: [] })])
    const noList = mountWorkspace()
    await flush()
    expect(noList.find('[data-testid="chat-model-chip"]').exists()).toBe(false)
  })

  it('切换在途禁用发送；成功后头部与详情同步，运行中那轮标注“下一轮生效”', async () => {
    stubWide(true)
    listAgentProxies.mockResolvedValue([offeringProxy()])
    getClaudeSession.mockImplementation(async (id: string) => agentDetail({ id }))
    const pending = deferred<SessionDetail>()
    switchSessionModel.mockReturnValueOnce(pending.promise)
    const wrapper = mountWorkspace()
    await flush()

    await wrapper.find('[data-testid="chat-model-chip"]').trigger('click')
    await bodyFind('[data-testid="chat-model-option"][data-model-id="opus"]').trigger('click')
    await bodyFind('[data-testid="chat-effort-option"][data-effort="low"]').trigger('click')
    await bodyFind('[data-testid="chat-model-confirm"]').trigger('click')
    await flush()

    expect(switchSessionModel).toHaveBeenCalledWith('sess-a', { model: 'opus', effort: 'low' })
    expect(wrapper.find('[data-testid="chat-send"]').attributes('disabled'), '切换在途禁发').toBeDefined()

    pending.resolve(agentDetail({ id: 'sess-a', model: 'opus', effort: 'low' }))
    await flush()

    expect(wrapper.find('[data-testid="chat-send"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="chat-model-chip"]').text()).toContain('claude-opus-4-5')
    expect(wrapper.find('[data-testid="chat-model-next-turn"]').text()).toBe('下一轮生效')
  })
})