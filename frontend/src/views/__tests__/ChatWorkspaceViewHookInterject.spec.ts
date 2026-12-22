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


describe('插话（票 67）', () => {
  it('hook 行可插话：出输入框、chat-composer 仍无；不留“看进展”入口；留话成功清空输入框', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({
      state: 'running',
      interject: interjectBlock() as never,
      conversation: localConversation(),
    }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="interject-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="interject-note"]').text()).toContain('这一轮正在跑')
    expect(wrapper.find('[data-testid="conversation-fork"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="interject-view"]').exists()).toBe(false)
    expect(wrapper.findAll('button').filter((node) => node.text() === '看进展')).toHaveLength(0)

    await wrapper.find('[data-testid="interject-input"] textarea').setValue('记得跑一遍测试')
    await wrapper.find('[data-testid="interject-send"]').trigger('click')
    await flush()

    expect(interjectApiMock).toHaveBeenCalledWith({
      session_id: 'sess-a',
      agent_id: 'agent-1',
      text: '记得跑一遍测试',
    })
    expect(commandAuthMock).toHaveBeenCalledWith(expect.anything(), 'instruction.interject', {
      session_row_id: 'sess-a',
      text: '记得跑一遍测试',
    })
    expect(wrapper.find('[data-testid="chat-interject"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-interject-status"]').text()).toBe('留给电脑上的对话，一轮结束时送达')
    expect(listInstructionsMock).toHaveBeenCalledWith('sess-a')
    expect((wrapper.find('[data-testid="interject-input"] textarea').element as HTMLTextAreaElement).value).toBe('')
  })

  it('留话失败：输入框保留草稿可重试，toast 服务端白话', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({
      state: 'running',
      interject: interjectBlock() as never,
      conversation: localConversation(),
    }))
    interjectApiMock.mockRejectedValueOnce(new ApiError(409, 'agent_offline', '电脑上的远程助手不在线'))
    const wrapper = mountWorkspace()
    await flush()

    await wrapper.find('[data-testid="interject-input"] textarea').setValue('再试一次')
    await wrapper.find('[data-testid="interject-send"]').trigger('click')
    await flush()

    expect(showToastMock).toHaveBeenCalledWith('电脑上的远程助手不在线')
    expect((wrapper.find('[data-testid="interject-input"] textarea').element as HTMLTextAreaElement).value).toBe('再试一次')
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

    expect(wrapper.find('[data-testid="interject-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="interject-view"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('看进展')
    expect(wrapper.findAll('button').filter((node) => node.text() === '看进展')).toHaveLength(0)
    expect(wrapper.find('[data-testid="conversation-fork"]').exists()).toBe(true)
    expect(listSessionMessages).toHaveBeenCalledWith('follow-row-9', 0, 100)
  })

  it('no_hook 跟随行：没有留话输入框，改成“在网页上继续”输入框', async () => {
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
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('placeholder')).toBe('在网页上继续这条对话')
  })

  it('值守挂起：横幅出倒计时，“结束等待”调 POST /notices/{id}/end', async () => {
    stubWide(true)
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

    const banner = wrapper.find('[data-testid="stop-hold-banner"]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toMatch(/还剩 \d+ 秒/)
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('电脑上在等你回话')
    await wrapper.find('[data-testid="stop-hold-end"]').trigger('click')
    await flush()
    expect(endNoticeHoldMock).toHaveBeenCalledWith('notice-hold-9')
  })
})