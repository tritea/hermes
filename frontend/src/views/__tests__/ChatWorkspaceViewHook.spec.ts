// 统一对话页的工作台用例（票 68 改写票 48 A / 65 / 67 的 hook 只读、看进展、
// 插话用例）：输入框按“谁在驱动”三选一（留话 / 直接发 / 在网页上继续）、
// 输入框下方的动作区（在电脑上继续、复制一份继续、离线说明）、看进展与
// 留话、挂起横幅与结束等待、守卫拒绝文案。共享造数在 test-utils。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ChatWorkspaceView from '@/views/ChatWorkspaceView.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { resetOpenGroupCache } from '@/components/useChatOpenGroup'
import { dispatchEvent } from '@/realtime/wiring'
import { ApiError } from '@/api/client'
import { StreamEventType } from '@/api/schema'
import type { SessionDetail } from '@/api/schema'
import type { Conversation } from '@/api/conversationSchema'
import * as endpoints from '@/api/endpoints'
import { followLocalSession } from '@/api/agentFollow'
import { interject as interjectApi } from '@/api/agentInterject'
import { sayConversation } from '@/api/say'
import { listConversations } from '@/api/agentConversations'
import {
  agentMessageEvent,
  detailRow as baseDetailRow,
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
  stopSession: vi.fn(),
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
  listInstructions: vi.fn(),
  cancelInstruction: vi.fn(),
  endNoticeHold: vi.fn(),
}))

vi.mock('@/api/agentFollow', () => ({ followLocalSession: vi.fn() }))
vi.mock('@/api/agentInterject', () => ({ interject: vi.fn() }))
vi.mock('@/api/say', () => ({ sayConversation: vi.fn() }))
vi.mock('@/api/agentConversations', () => ({ listConversations: vi.fn() }))

const showToastMock = vi.hoisted(() => vi.fn())
const showConfirmDialogMock = vi.hoisted(() => vi.fn())
vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock, showConfirmDialog: showConfirmDialogMock }
})

vi.mock('@/security/sessionSigning', async () => {
  const actual = await vi.importActual<typeof import('@/security/sessionSigning')>('@/security/sessionSigning')
  return { ...actual, commandAuth: commandAuthMock }
})
const commandAuthMock = vi.hoisted(() => vi.fn(() => Promise.resolve(undefined)))
vi.mock('@/security/pairing', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/security/pairing')>()
  return {
    ...actual,
    isSecureCryptoAvailable: () => true,
    getPairedProxy: vi.fn(async () => undefined),
    getLatestPairedProxy: vi.fn(async () => undefined),
  }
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

function conversationFor(detail: SessionDetail, overrides: Partial<Conversation> = {}): Conversation {
  const hook = detail.source === 'hook'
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
    web_session_id: hook ? null : detail.id,
    local_session_id: hook ? detail.id : null,
    view_only: detail.view_only === true,
    state: detail.state ?? 'idle',
    pending_requests: 0,
    driver: {
      state: hook ? 'local_running' : detail.state === 'running' ? 'web_running' : 'none',
      agent_online: true,
      updated_at: '2026-01-02T00:00:00Z',
    },
    created_at: detail.created_at ?? '2026-01-01T00:00:00Z',
    agent_id: 'agent-1',
    row_ids: hook ? [detail.id] : [detail.id],
    ...overrides,
  }
}

function detailRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  const base = baseDetailRow(overrides)
  if (overrides.conversation !== undefined) return base
  return { ...base, conversation: conversationFor(base) }
}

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
const followLocalSessionMock = vi.mocked(followLocalSession)
const listInstructionsMock = vi.mocked(endpoints.listInstructions)
const endNoticeHoldMock = vi.mocked(endpoints.endNoticeHold)
const interjectApiMock = vi.mocked(interjectApi)
const sayConversationMock = vi.mocked(sayConversation)
const listConversationsMock = vi.mocked(listConversations)

enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  resetChatSidebarCache()
  resetOpenGroupCache()
  listConversationsMock.mockReset()
  listConversationsMock.mockResolvedValue({ items: [], total: 0, page: 1, limit: 50 })
  routeParams.value = { id: 'sess-a' }
  routeQuery.value = { agent: 'agent-1' }
  for (const fn of [listClaudeSessions, getClaudeSession, listSessionMessages, sendSessionMessage, getSettings, listRequestsHistory, getRequestDetail, submitDecision, listAgentProxies, resumeAgentSession, listAgentFolders, listResumableSessions, listAgentDirs, stopAllAgentSessions]) {
    fn.mockReset()
  }
  pushMock.mockReset()
  replaceMock.mockReset()
  showToastMock.mockReset()
  commandAuthMock.mockReset()
  commandAuthMock.mockResolvedValue(undefined)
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
  followLocalSessionMock.mockReset()
  followLocalSessionMock.mockResolvedValue({ follow_session_id: 'follow-row-1', online: true })
  listInstructionsMock.mockReset()
  listInstructionsMock.mockResolvedValue([])
  endNoticeHoldMock.mockReset()
  endNoticeHoldMock.mockResolvedValue(undefined)
  interjectApiMock.mockReset()
  interjectApiMock.mockImplementation(async ({ text }: { text: string }) => ({
    id: 'ins-new-1',
    body: text,
    status: 'queued',
    created_via: 'web',
    on_stop: true,
    on_prompt: false,
    created_at: '2026-01-02T00:00:00Z',
    delivered_at: null,
    delivered_via: '',
  }))
  sayConversationMock.mockReset()
  sayConversationMock.mockResolvedValue({ route: 'web_direct', instruction: null })
})

afterEach(() => {
  vi.unstubAllGlobals()
})

function hookDetail(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return detailRow({ source: 'hook', session_key: 'hook-claude-key', cwd: 'C:/work', state: 'idle', ...overrides })
}

function interjectBlock(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    enabled: true,
    local_session_id: 'sess-a',
    state: 'running',
    hold_until: null,
    hold_notice_id: null,
    ...overrides,
  }
}

function localConversation(overrides: Partial<Conversation> = {}): Conversation {
  return conversationFor(hookDetail({ state: 'running' }), {
    driver: { state: 'local_running', agent_online: true, updated_at: '2026-01-02T00:00:00Z' },
    ...overrides,
  })
}

describe('统一对话页（票 68）', () => {
  it('本机行电脑上在跑：统一输入框 + 头部菜单里的“复制一份继续”，没有插话输入框/停止钮', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({
      state: 'running',
      interject: interjectBlock() as never,
      conversation: localConversation(),
    }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-input"]').exists(), '统一输入框').toBe(true)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="interject-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="interject-composer"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(false)
    const menu = wrapper.find('[data-testid="chat-header-menu"]')
    await menu.trigger('click')
    expect(wrapper.find('[data-testid="menu-continue-computer"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="menu-fork"]').text()).toBe('复制一份继续')
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('电脑上在跑')
    expect(listSessionMessages).toHaveBeenCalledWith('sess-a', 0, 100)
  })

  it('网页上在跑：统一输入框发话走 say，“在电脑上继续”与“复制一份继续”在头部菜单', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({ id: 'web-1', source: 'agent', state: 'running' }))
    routeParams.value = { id: 'web-1' }
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(false)
    const menu = wrapper.find('[data-testid="chat-header-menu"]')
    await menu.trigger('click')
    expect(wrapper.find('[data-testid="menu-continue-computer"]').text()).toBe('在电脑上继续')
    expect(wrapper.find('[data-testid="menu-fork"]').text()).toBe('复制一份继续')
    await menu.trigger('click')
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('继续干活')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(sayConversationMock).toHaveBeenCalledWith('web-1', expect.objectContaining({ text: '继续干活' }))
    expect(sendSessionMessage).not.toHaveBeenCalled()
  })

  it('本机行挂载即拉过程痕迹（GET /requests?status=done&kind=permission，上限同票 09）', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({ state: 'running', interject: interjectBlock() as never, conversation: localConversation() }))
    listRequestsHistory.mockResolvedValue({
      items: [
        {
          id: 'req-done-1',
          kind: 'permission',
          status: 'approved',
          tool_name: 'Bash',
          summary: 'command=npm test',
          created_at: '2026-01-02T00:10:00Z',
          session: { id: 'sess-a', project_name: 'hermes', cwd: 'C:/work', state: 'idle', title: '', short_key: 'c3d4', sub_agent: false },
          token: { id: 'tok-1', name: 'hooks' },
          wait_until: null,
          seconds_left: 0,
        },
      ],
      total: 1,
    })
    const wrapper = mountWorkspace()
    await flush()

    expect(listRequestsHistory).toHaveBeenCalledWith({ status: 'done', session_id: 'sess-a', kind: 'permission', limit: 5, page: 1 })
    expect(wrapper.find('[data-testid="chat-request-trace"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-request-trace"]').text()).toContain('Bash')
  })

  it('复制一份继续：从头部菜单点按，按 mode=fork 续开（带签名载荷）并跳新对话', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({
      state: 'running',
      interject: interjectBlock() as never,
      conversation: localConversation(),
    }))
    const wrapper = mountWorkspace()
    await flush()

    await wrapper.find('[data-testid="chat-header-menu"]').trigger('click')
    await wrapper.find('[data-testid="menu-fork"]').trigger('click')
    await flush()
    expect(resumeAgentSession).toHaveBeenLastCalledWith({
      agent_id: 'agent-1',
      session_id: 'hook-claude-key',
      mode: 'fork',
      folder: 'C:/work',
      auth: undefined,
    })
    expect(commandAuthMock).toHaveBeenLastCalledWith(expect.anything(), 'session.resume', {
      cwd: 'C:/work',
      fork: true,
      session_id: 'hook-claude-key',
    })
    expect(pushMock).toHaveBeenLastCalledWith('/chat/sess-forked')
  })

  it('本机行页面不再渲染“看进展”入口（票 68）；没有跟随行时消息按当前行拉取', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({
      state: 'running',
      interject: interjectBlock() as never,
      conversation: localConversation(),
    }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(true)
    expect(listSessionMessages).toHaveBeenCalledWith('sess-a', 0, 100)
    expect(wrapper.find('[data-testid="interject-view"]').exists()).toBe(false)
    expect(wrapper.findAll('button').filter((node) => node.text() === '看进展')).toHaveLength(0)
    expect(followLocalSessionMock).not.toHaveBeenCalled()
  })

  it('只读跟随行都没在跑：统一输入框（同一占位），发送走 say 对跟随行发话', async () => {
    stubWide(true)
    const viewOnlyDetail = detailRow({
      id: 'follow-row-1',
      source: 'agent',
      view_only: true,
      state: 'ended',
      conversation: conversationFor(detailRow({ id: 'follow-row-1', source: 'agent', state: 'ended' }), {
        web_session_id: 'follow-row-1',
        driver: { state: 'none', agent_online: true, updated_at: '' },
      }),
    })
    const writableDetail = detailRow({
      id: 'follow-row-1',
      source: 'agent',
      view_only: false,
      state: 'running',
      conversation: conversationFor(detailRow({ id: 'follow-row-1', source: 'agent', state: 'running' }), {
        web_session_id: 'follow-row-1',
        driver: { state: 'web_running', agent_online: true, updated_at: '' },
      }),
    })
    routeParams.value = { id: 'follow-row-1' }
    getClaudeSession.mockResolvedValueOnce(viewOnlyDetail).mockResolvedValue(writableDetail)
    sayConversationMock.mockResolvedValueOnce({ route: 'web_resume', instruction: null })
    const wrapper = mountWorkspace()
    await flush()

    const textarea = wrapper.find('[data-testid="chat-input"] textarea')
    expect(textarea.exists()).toBe(true)
    expect(textarea.attributes('placeholder')).toBe('输入消息，随时发送')
    expect(wrapper.find('[data-testid="chat-send"]').attributes('aria-label')).toBe('发送')
    await textarea.setValue('接着聊')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(followLocalSessionMock).not.toHaveBeenCalled()
    expect(sayConversationMock).toHaveBeenCalledWith('follow-row-1', expect.objectContaining({ text: '接着聊' }))
    expect(sendSessionMessage).not.toHaveBeenCalled()
  })

  it('守卫命中（session_active_locally）的拒绝事件按成员行集合匹配并 toast 票 64 白话', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({
      id: 'local-a',
      state: 'idle',
      conversation: localConversation({
        id: 'web-a',
        web_session_id: 'web-a',
        local_session_id: 'local-a',
        row_ids: ['web-a', 'local-a'],
        driver: { state: 'none', agent_online: true, updated_at: '' },
      }),
    }))
    routeParams.value = { id: 'local-a' }
    mountWorkspace()
    await flush()

    dispatchEvent({
      seq: 30,
      type: StreamEventType.AgentSessionRejected,
      ref_id: 'web-a',
      payload: { claude_session_id: 'local-a', code: 'session_active_locally' },
      created_at: '2026-01-02T00:15:00Z',
    })
    await flush()
    expect(showToastMock).toHaveBeenCalledWith(expect.stringContaining('电脑上的窗口可能还在写这个对话'))

    // message_rejected 落在另一个成员行（网页行）上也由面板按集合匹配并
    // 给票 64 的白话原因。
    dispatchEvent({
      seq: 31,
      type: StreamEventType.AgentMessageRejected,
      ref_id: 'web-a',
      payload: { claude_session_id: 'web-a', code: 'session_active_locally' },
      created_at: '2026-01-02T00:16:00Z',
    })
    await flush()
    expect(showToastMock).toHaveBeenCalledWith(expect.stringContaining('这条消息没能送到'))
  })

  it('远程助手离线：留话输入框禁用，上方一行小提示（票 71 B 收敛说明）', async () => {
    stubWide(true)
    listAgentProxies.mockResolvedValue([proxyRow({ online: false })])
    getClaudeSession.mockResolvedValue(hookDetail({
      state: 'running',
      interject: interjectBlock() as never,
      conversation: localConversation({
        driver: { state: 'local_running', agent_online: false, updated_at: '' },
      }),
    }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="conversation-offline"]').exists(), '下方不再有大说明行').toBe(false)
    expect(wrapper.find('[data-testid="composer-hint"]').text()).toContain('电脑上的远程助手不在线')
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="chat-send"]').attributes('disabled')).toBeDefined()
  })

  // 票 73：输入框上方只留一行（不能发话的原因/挂起状态），不再渲染多条
  // 说明行；暂停/未配对的原因写在这一行里。
  it('网页上在跑且远程助手暂停：上方一行原因提示且输入框禁用，停止键仍在', async () => {
    stubWide(true)
    listAgentProxies.mockResolvedValue([proxyRow({ paused: true })])
    getClaudeSession.mockResolvedValue(detailRow({ id: 'web-1', source: 'agent', state: 'running' }))
    routeParams.value = { id: 'web-1' }
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="composer-hint"]').text()).toContain('远程助手已在电脑上暂停')
    expect(wrapper.find('[data-testid="composer-line"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-paused"]').exists(), '不再单独渲染多条提示行').toBe(false)
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(true)
  })

  it('没有配对设备：输入框上方一行配对原因且发送禁用', async () => {
    stubWide(true)
    listAgentProxies.mockResolvedValue([proxyRow({ require_signed: 'all', proxy_fp: 'fp-1' })])
    getClaudeSession.mockResolvedValue(detailRow({ id: 'web-1', source: 'agent', state: 'running' }))
    routeParams.value = { id: 'web-1' }
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="composer-hint"]').text()).toContain('这台助手要求先完成设备配对')
    expect(wrapper.find('[data-testid="chat-signing-blocked"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeDefined()
  })

  it('生成过程中：不再显示“正在生成/并入当前轮”说明行，输入可用、停止钮在场', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({ id: 'web-1', source: 'agent', state: 'running' }))
    routeParams.value = { id: 'web-1' }
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-steering"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(true)
  })

  it('电脑上在跑但 interject.enabled=false：统一输入框可用，新服务端不再给 noHook 提示', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({
      state: 'running',
      interject: interjectBlock({ enabled: false, local_session_id: null, state: null, hold_notice_id: null }) as never,
      conversation: localConversation(),
    }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="interject-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="conversation-interject-unavailable"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="composer-hint"]').exists()).toBe(false)
  })

  // 票 68 审查修复：工作台发送走面板回显通道——回显、对账、异步拒绝标
  // 未送达、重发与同步失败保留草稿都要在对话页生效。
  it('发送先上屏回显，回放到账转已送达；异步拒绝标未送达并可重发', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({ id: 'web-1', source: 'agent', state: 'running' }))
    routeParams.value = { id: 'web-1' }
    const wrapper = mountWorkspace()
    await flush()

    const textarea = wrapper.find('[data-testid="chat-input"] textarea')
    await textarea.setValue('第一条')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(sayConversationMock).toHaveBeenCalledWith('web-1', expect.objectContaining({ text: '第一条' }))
    expect(sendSessionMessage).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="chat-echo"]').attributes('data-status')).toBe('sending')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('')

    listSessionMessages.mockResolvedValue({
      messages: [{ seq: 1, role: 'user', content_type: 'text', text: '第一条', created_at: '2026-01-02T00:00:00Z' }],
      has_more: false,
    })
    dispatchEvent(agentMessageEvent('web-1', 100))
    await flush()
    expect(wrapper.find('[data-testid="chat-echo"]').attributes('data-status')).toBe('sent')
    // 网页路径 route 写到回显上：标注取代普通“已并入当前轮”。
    expect(wrapper.find('[data-testid="chat-echo-status"]').text()).toBe('网页这边正在跑，已发过去')

    await textarea.setValue('会被拒的消息')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(wrapper.findAll('[data-testid="chat-echo"]')).toHaveLength(2)
    dispatchEvent({
      seq: 101,
      type: StreamEventType.AgentMessageRejected,
      ref_id: 'web-1',
      payload: { claude_session_id: 'web-1', code: 'session_active_locally' },
      created_at: '2026-01-02T00:16:00Z',
    })
    await flush()
    const rejected = wrapper.findAll('[data-testid="chat-echo"]')[1]!
    expect(rejected.attributes('data-status')).toBe('failed')
    expect(rejected.find('[data-testid="chat-echo-status"]').text()).toContain('未送达：电脑上的窗口可能还在写')
    expect(showToastMock).toHaveBeenCalledWith(expect.stringContaining('这条消息没能送到'))
    // 重发重新走统一发话，副本回到发送中。
    await rejected.find('[data-testid="chat-echo-resend"]').trigger('click')
    await flush()
    expect(sayConversationMock).toHaveBeenLastCalledWith('web-1', expect.objectContaining({ text: '会被拒的消息' }))
    expect(wrapper.findAll('[data-testid="chat-echo"]')[1]!.attributes('data-status')).toBe('sending')
  })

  it('已结束的远程对话从网页继续：回放对账后 toast“会话已续开，消息已送达”', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({
      id: 'web-1',
      source: 'agent',
      state: 'ended',
      conversation: conversationFor(detailRow({ id: 'web-1', source: 'agent', state: 'ended' }), {
        driver: { state: 'none', agent_online: true, updated_at: '' },
      }),
    }))
    routeParams.value = { id: 'web-1' }
    const wrapper = mountWorkspace()
    await flush()

    sayConversationMock.mockResolvedValueOnce({ route: 'web_resume', instruction: null })
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('接着聊')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(sayConversationMock).toHaveBeenCalledWith('web-1', expect.objectContaining({ text: '接着聊' }))
    listSessionMessages.mockResolvedValue({
      messages: [{ seq: 1, role: 'user', content_type: 'text', text: '接着聊', created_at: '2026-01-02T00:00:00Z' }],
      has_more: false,
    })
    dispatchEvent(agentMessageEvent('web-1', 120))
    await flush()
    expect(showToastMock).toHaveBeenCalledWith('会话已续开，消息已送达')
  })

  it('同步 HTTP 失败：回显转发送失败、保留草稿，可重发', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({ id: 'web-1', source: 'agent', state: 'running' }))
    routeParams.value = { id: 'web-1' }
    sayConversationMock.mockRejectedValueOnce(new ApiError(409, 'agent_offline', '电脑上的远程助手不在线'))
    const wrapper = mountWorkspace()
    await flush()

    const textarea = wrapper.find('[data-testid="chat-input"] textarea')
    await textarea.setValue('会失败的消息')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(showToastMock).toHaveBeenCalledWith('电脑上的远程助手不在线')
    const echo = wrapper.find('[data-testid="chat-echo"]')
    expect(echo.attributes('data-status')).toBe('failed')
    expect(echo.find('[data-testid="chat-echo-status"]').text()).toBe('发送失败')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('会失败的消息')

    await echo.find('[data-testid="chat-echo-resend"]').trigger('click')
    await flush()
    expect(sayConversationMock).toHaveBeenLastCalledWith('web-1', expect.objectContaining({ text: '会失败的消息' }))
    expect(wrapper.find('[data-testid="chat-echo"]').attributes('data-status')).toBe('sending')
  })

  it('跟随行建好后立即并入成员行集合：守卫拒绝与审批请求都按新行匹配', async () => {
    stubWide(true)
    const initial = detailRow({
      id: 'local-a',
      source: 'hook',
      state: 'idle',
      conversation: conversationFor(detailRow({ id: 'local-a', source: 'hook', state: 'idle' }), {
        id: 'local-a',
        web_session_id: null,
        local_session_id: 'local-a',
        row_ids: ['local-a'],
        driver: { state: 'none', agent_online: true, updated_at: '' },
      }),
    })
    routeParams.value = { id: 'local-a' }
    getClaudeSession.mockResolvedValue(initial)
    const wrapper = mountWorkspace()
    await flush()

    await wrapper.find('[data-testid="chat-input"] textarea').setValue('从网页继续')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(followLocalSessionMock).toHaveBeenCalledWith({ agent_id: 'agent-1', local_session_id: 'local-a' })
    expect(sayConversationMock).toHaveBeenCalledWith(
      'local-a',
      expect.objectContaining({ text: '从网页继续', local_session_id: 'local-a' }),
    )
    expect(sendSessionMessage).not.toHaveBeenCalled()

    dispatchEvent({
      seq: 110,
      type: StreamEventType.AgentMessageRejected,
      ref_id: 'follow-row-1',
      payload: { claude_session_id: 'follow-row-1', code: 'session_active_locally' },
      created_at: '2026-01-02T00:17:00Z',
    })
    await flush()
    expect(showToastMock).toHaveBeenCalledWith(expect.stringContaining('这条消息没能送到'))
    expect(wrapper.find('[data-testid="chat-echo"]').attributes('data-status')).toBe('failed')

    dispatchEvent({
      seq: 111,
      type: StreamEventType.RequestCreated,
      ref_id: 'req-follow',
      payload: {
        id: 'req-follow', kind: 'permission', status: 'pending', tool_name: 'Bash', summary: 'command=npm test',
        created_at: '2026-01-02T00:10:00Z',
        session: { id: 'follow-row-1', project_name: 'work', cwd: 'C:/work', state: 'running', title: '', short_key: 'c3d4', sub_agent: false },
        token: { id: 't-1', name: 'proxy' }, wait_until: '2026-01-02T00:12:00Z', seconds_left: 120,
      },
      created_at: '2026-01-02T00:18:00Z',
    })
    await flush()
    expect(wrapper.find('[data-testid="chat-permission-card"]').exists()).toBe(true)
  })

  // 票 68 审查修复：旧服务端缺 conversation 块时按旧字段推导形态。
  it('旧服务端（conversation=null）：代理行直接发，hook 行保留留话/继续入口', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({
      id: 'web-old', source: 'agent', state: 'running', token_name: '工作机', conversation: null,
    }))
    routeParams.value = { id: 'web-old' }
    const legacyAgent = mountWorkspace()
    await flush()
    expect(legacyAgent.find('[data-testid="chat-input"]').exists()).toBe(true)
    expect(legacyAgent.find('[data-testid="conversation-no-agent"]').exists()).toBe(false)
    await legacyAgent.find('[data-testid="chat-input"] textarea').setValue('旧服务端直发')
    await legacyAgent.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(sendSessionMessage).toHaveBeenLastCalledWith('web-old', '旧服务端直发')
    legacyAgent.unmount()

    getClaudeSession.mockResolvedValue(detailRow({
      id: 'hook-old', source: 'hook', state: 'running', token_name: '工作机', conversation: null,
      interject: interjectBlock({ local_session_id: 'hook-old' }) as never,
    }))
    routeParams.value = { id: 'hook-old' }
    const legacyInterject = mountWorkspace()
    await flush()
    expect(legacyInterject.find('[data-testid="chat-input"]').exists(), '统一输入框').toBe(true)
    expect(legacyInterject.find('[data-testid="interject-input"]').exists()).toBe(false)
    expect(legacyInterject.find('[data-testid="conversation-no-agent"]').exists()).toBe(false)
    legacyInterject.unmount()

    getClaudeSession.mockResolvedValue(detailRow({
      id: 'hook-old-2', source: 'hook', state: 'running', token_name: '工作机', conversation: null,
    }))
    routeParams.value = { id: 'hook-old-2' }
    const legacyContinue = mountWorkspace()
    await flush()
    expect(legacyContinue.find('[data-testid="chat-input"]').exists()).toBe(true)
    expect(legacyContinue.find('[data-testid="chat-input"] textarea').attributes('placeholder')).toBe('输入消息，随时发送')
    expect(legacyContinue.find('[data-testid="conversation-no-agent"]').exists()).toBe(false)
  })

  it('本机行已结束且没有网页行：统一输入框可用（可由服务器续开），不显示“会话已结束”', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({
      id: 'hook-ended',
      source: 'hook',
      state: 'ended',
      conversation: conversationFor(detailRow({ id: 'hook-ended', source: 'hook', state: 'ended' }), {
        id: 'hook-ended',
        web_session_id: null,
        local_session_id: 'hook-ended',
        row_ids: ['hook-ended'],
        driver: { state: 'none', agent_online: true, updated_at: '' },
      }),
    }))
    routeParams.value = { id: 'hook-ended' }
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('placeholder')).toBe('输入消息，随时发送')
    expect(wrapper.find('[data-testid="chat-ended"]').exists()).toBe(false)
  })

  it('切对话后迟到的旧详情响应被丢弃，不跳转规范地址也不覆盖新对话', async () => {
    stubWide(true)
    let resolveOld!: (detail: SessionDetail) => void
    const old = new Promise<SessionDetail>((resolve) => {
      resolveOld = resolve
    })
    getClaudeSession.mockReset()
    getClaudeSession.mockImplementationOnce(() => old).mockImplementation(async (id: string) => detailRow({ id, state: 'idle' }))
    const wrapper = mountWorkspace()
    await flush()
    routeParams.value = { id: 'sess-b' }
    await flush()
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('没在跑')

    resolveOld(detailRow({
      id: 'sess-a',
      state: 'running',
      conversation: conversationFor(detailRow({ id: 'sess-a' }), {
        id: 'web-a',
        web_session_id: 'web-a',
        row_ids: ['web-a'],
        driver: { state: 'web_running', agent_online: true, updated_at: '' },
      }),
    }))
    await flush()
    expect(replaceMock).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('没在跑')
  })
})
