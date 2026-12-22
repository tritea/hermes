// 统一对话页的插话工作台用例（票 68/73）：所有驱动状态同一个统一输入框，
// 电脑上在跑/值守挂起时发送走服务器的统一 say 端点，回应带指令即并入
// 气泡；挂起倒计时与“结束等待”在输入框上方一行（不在消息流顶部）；没有
// 留话输入框、长说明与底部动作区。共享造数在 test-utils。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ChatWorkspaceView from '@/views/ChatWorkspaceView.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { resetOpenGroupCache } from '@/components/useChatOpenGroup'
import { ApiError } from '@/api/client'
import type { SessionDetail } from '@/api/schema'
import type { Conversation } from '@/api/conversationSchema'
import * as endpoints from '@/api/endpoints'
import { followLocalSession } from '@/api/agentFollow'
import { interject as interjectApi } from '@/api/agentInterject'
import { sayConversation } from '@/api/say'
import { listConversations } from '@/api/agentConversations'
import {
  detailRow as baseDetailRow,
  flush,
  mountWorkspace,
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

const commandAuthMock = vi.hoisted(() => vi.fn(() => Promise.resolve(undefined)))
vi.mock('@/security/sessionSigning', async () => {
  const actual = await vi.importActual<typeof import('@/security/sessionSigning')>('@/security/sessionSigning')
  return { ...actual, commandAuth: commandAuthMock }
})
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
    row_ids: [detail.id],
    ...overrides,
  }
}

function detailRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  const base = baseDetailRow(overrides)
  if (overrides.conversation !== undefined) return base
  return { ...base, conversation: conversationFor(base) }
}

const listSessionMessages = vi.mocked(endpoints.listSessionMessages)
const getClaudeSession = vi.mocked(endpoints.getClaudeSession)
const listInstructionsMock = vi.mocked(endpoints.listInstructions)
const endNoticeHoldMock = vi.mocked(endpoints.endNoticeHold)
const followLocalSessionMock = vi.mocked(followLocalSession)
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
  getClaudeSession.mockReset()
  listSessionMessages.mockReset()
  listInstructionsMock.mockReset()
  endNoticeHoldMock.mockReset()
  showToastMock.mockReset()
  commandAuthMock.mockReset()
  commandAuthMock.mockResolvedValue(undefined)
  listSessionMessages.mockResolvedValue({ messages: [], has_more: false })
  listInstructionsMock.mockResolvedValue([])
  endNoticeHoldMock.mockResolvedValue(undefined)
  followLocalSessionMock.mockReset()
  followLocalSessionMock.mockResolvedValue({ follow_session_id: 'follow-row-1', online: true })
  sayConversationMock.mockReset()
  sayConversationMock.mockResolvedValue({ route: 'web_direct', instruction: null })
  vi.mocked(endpoints.getSettings).mockResolvedValue({ instruction_templates: [], deny_on_timeout: true } as never)
  vi.mocked(endpoints.listRequestsHistory).mockResolvedValue({ items: [], total: 0 })
  vi.mocked(endpoints.getRequestDetail).mockRejectedValue(new Error('no detail in this test'))
  vi.mocked(endpoints.submitDecision).mockResolvedValue({ status: 'approved', response_status: 'sent' })
  vi.mocked(endpoints.listAgentProxies).mockResolvedValue([
    { agent_id: 'agent-1', name: '工作机', online: true, folders: ['C:/work'], running_sessions: 0 },
  ])
  vi.mocked(endpoints.listAgentFolders).mockResolvedValue([])
  vi.mocked(endpoints.listResumableSessions).mockResolvedValue({ items: [], total: 0, offset: 0, limit: 50 })
  vi.mocked(endpoints.listAgentDirs).mockResolvedValue({ items: [], total: 0, offset: 0, limit: 50 })
  vi.mocked(endpoints.listClaudeSessions).mockResolvedValue([
    {
      id: 'sess-a',
      state: 'running',
      project_name: 'hermes',
      display_name: 'hermes',
      short_key: 'c3d4',
      sub_agent: false,
      pending_requests: 0,
      source: 'agent',
      token_name: '工作机',
      last_event_at: '2026-01-02T00:00:00Z',
      created_at: '2026-01-01T00:00:00Z',
    },
  ])
  vi.mocked(endpoints.stopAllAgentSessions).mockResolvedValue({ stopped: 0 })
  vi.mocked(endpoints.resumeAgentSession).mockResolvedValue({ claude_session_id: 'sess-forked' })
  vi.mocked(endpoints.stopSession).mockResolvedValue(undefined)
  pushMock.mockReset()
  replaceMock.mockReset()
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

describe('插话（票 67/73 统一输入）', () => {
  it('电脑上在跑：统一输入框发话走统一 say，回应带指令即并入气泡；不留“看进展”入口', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({
      state: 'running',
      interject: interjectBlock() as never,
      conversation: localConversation(),
    }))
    const instruction = {
      id: 'ins-new-1',
      body: '记得跑一遍测试',
      status: 'queued',
      created_via: 'web',
      on_stop: true,
      on_prompt: false,
      created_at: '2026-01-02T00:00:00Z',
      delivered_at: null,
      delivered_via: '',
    }
    sayConversationMock.mockResolvedValueOnce({ route: 'queued', instruction })
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="interject-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-input"]').exists(), '统一输入框').toBe(true)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="interject-note"]').exists(), '不再有长说明行').toBe(false)
    expect(wrapper.find('[data-testid="composer-line"]').exists()).toBe(false)
    await wrapper.find('[data-testid="chat-header-menu"]').trigger('click')
    expect(wrapper.find('[data-testid="menu-fork"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="interject-view"]').exists()).toBe(false)
    expect(wrapper.findAll('button').filter((node) => node.text() === '看进展')).toHaveLength(0)

    const textarea = wrapper.find('[data-testid="chat-input"] textarea')
    await textarea.setValue('记得跑一遍测试')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    expect(sayConversationMock).toHaveBeenCalledWith(
      'sess-a',
      expect.objectContaining({ text: '记得跑一遍测试', local_session_id: 'sess-a' }),
    )
    expect(wrapper.find('[data-testid="chat-interject"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-interject-status"]').text()).toBe('留给电脑上的对话，一轮结束时送达')
    expect(wrapper.findAll('[data-testid="chat-echo"]'), '指令路径撤掉乐观回显').toHaveLength(0)
    expect(listInstructionsMock).toHaveBeenCalledWith('sess-a')
    expect((wrapper.find('[data-testid="chat-input"] textarea').element as HTMLTextAreaElement).value).toBe('')
  })

  it('留话失败：统一输入框保留草稿可重试，toast 服务端白话', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({
      state: 'running',
      interject: interjectBlock() as never,
      conversation: localConversation(),
    }))
    sayConversationMock.mockRejectedValueOnce(new ApiError(409, 'agent_offline', '电脑上的远程助手不在线'))
    const wrapper = mountWorkspace()
    await flush()

    const textarea = wrapper.find('[data-testid="chat-input"] textarea')
    await textarea.setValue('再试一次')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    expect(showToastMock).toHaveBeenCalledWith('电脑上的远程助手不在线')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('再试一次')
  })

  it('已有跟随行：不再有“看进展”入口，消息从跟随行拉取', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({
      state: 'running',
      follow_session_id: 'follow-row-9',
      interject: interjectBlock() as never,
      conversation: localConversation({
        web_session_id: 'follow-row-9',
        local_session_id: 'sess-a',
        row_ids: ['follow-row-9', 'sess-a'],
      }),
    }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="interject-view"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('看进展')
    expect(wrapper.findAll('button').filter((node) => node.text() === '看进展')).toHaveLength(0)
    await wrapper.find('[data-testid="chat-header-menu"]').trigger('click')
    expect(wrapper.find('[data-testid="menu-fork"]').exists()).toBe(true)
    expect(listSessionMessages).toHaveBeenCalledWith('follow-row-9', 0, 100)
  })

  it('no_hook 跟随行：统一输入框（同一占位），不再有留话输入框', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({
      id: 'follow-1',
      source: 'agent',
      view_only: true,
      session_key: 'claude-key-a',
      cwd: 'C:/work',
      state: 'ended',
      interject: interjectBlock({ enabled: false, local_session_id: null, state: null, hold_notice_id: null }) as never,
      conversation: conversationFor(detailRow({ id: 'follow-1', source: 'agent', view_only: true, state: 'ended' }), {
        web_session_id: 'follow-1',
        driver: { state: 'none', agent_online: true, updated_at: '' },
      }),
    }))
    routeParams.value = { id: 'follow-1' }
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="interject-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('placeholder')).toBe('输入消息，随时发送')
  })

  it('值守挂起：倒计时与“结束等待”在输入框上方一行，消息流顶部无横幅，“结束等待”调 POST /notices/{id}/end', async () => {
    stubWide(true)
    listSessionMessages.mockResolvedValueOnce({
      messages: [{ seq: 1, role: 'user', content_type: 'text', text: '第一条消息', created_at: '2026-01-02T00:00:00Z' }],
      has_more: false,
    })
    getClaudeSession.mockResolvedValue(hookDetail({
      state: 'running',
      interject: interjectBlock({
        state: 'running',
        hold_until: new Date(Date.now() + 30_000).toISOString(),
        hold_notice_id: 'notice-hold-9',
      }) as never,
      conversation: localConversation({
        driver: { state: 'local_waiting', agent_online: true, updated_at: '' },
      }),
    }))
    const wrapper = mountWorkspace()
    await flush()

    // 不再在消息流顶部渲染横幅；消息列表第一个子元素仍是第一条消息。
    expect(wrapper.find('[data-testid="stop-hold-banner"]').exists()).toBe(false)
    const body = wrapper.find('[data-testid="chat-body"]')
    expect(body.element.firstElementChild?.getAttribute('data-testid')).toBe('chat-stream')
    const col = wrapper.find('.session-chat__col')
    expect(col.element.firstElementChild?.getAttribute('data-testid')).toBe('chat-message')
    // 倒计时与“结束等待”在输入框上方那一行（输入框仍压在这行之后）。
    const composer = wrapper.find('.session-chat__composer')
    const line = composer.find('[data-testid="composer-line"]')
    expect(line.exists()).toBe(true)
    expect(line.find('[data-testid="stop-hold-countdown"]').text()).toMatch(/电脑上的对话在等你回话，还剩 \d+ 秒/)
    const children = [...composer.element.children]
    expect(children[children.length - 1]!.classList.contains('chat-composer')).toBe(true)
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('电脑上在等你回话')
    await wrapper.find('[data-testid="stop-hold-end"]').trigger('click')
    await flush()
    expect(endNoticeHoldMock).toHaveBeenCalledWith('notice-hold-9')
  })
})
