// hook 会话只读的工作台用例（票 48 A 起 hook 来源只读；票 19 方案 C 的接管
// 确认、票 50 的提前可行性判断、票 51 的审批保留。票 55 起
// 从 ChatWorkspaceView.spec 拆出——覆盖不变，共享造数在
// test-utils/chatWorkspaceHarness）。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ChatWorkspaceView from '@/views/ChatWorkspaceView.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { dispatchEvent } from '@/realtime/wiring'
import { ApiError } from '@/api/client'
import { StreamEventType } from '@/api/schema'
import type { SessionDetail, StreamEvent } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { followLocalSession } from '@/api/agentFollow'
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

// 票 65：看进展走独立的 agentFollow 模块（新端点不在 endpoints.ts）。
vi.mock('@/api/agentFollow', () => ({ followLocalSession: vi.fn() }))

// vant 只替身 showToast 与 showConfirmDialog（jsdom 里两者都异步挂载，节点
// 断言不稳；后者是接管确认弹窗）：组件全量照旧装配。
const showToastMock = vi.hoisted(() => vi.fn())
const showConfirmDialogMock = vi.hoisted(() => vi.fn())

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock, showConfirmDialog: showConfirmDialogMock }
})

// 票 58：签名判定保持真实实现，只截获 commandAuth 以检查载荷。
const commandAuthMock = vi.hoisted(() => vi.fn(() => Promise.resolve(undefined)))
vi.mock('@/security/sessionSigning', async () => {
  const actual = await vi.importActual<typeof import('@/security/sessionSigning')>('@/security/sessionSigning')
  return { ...actual, commandAuth: commandAuthMock }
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
  commandAuthMock.mockReset()
  commandAuthMock.mockResolvedValue(undefined)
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
  followLocalSessionMock.mockReset()
  followLocalSessionMock.mockResolvedValue({ follow_session_id: 'follow-row-1', online: true })
})

afterEach(() => {
  vi.unstubAllGlobals()
})


// —— remote-agent 票 15 / spec 决策 21；票 48 A 起 hook 会话只读 ——
//
// hook 来源的对话是“本机记录”：网页只查看（历史、工具步骤行、轮次结束行
// 照常渲染），输入区换成一句说明 + 一个“在电脑上继续”的动作——走接管
// （确认 → 签名/配对检查 → 原地续开）；没有输入框、发送键、停止键与审批
// 动作。远程会话不受影响。

// hookDetail 造一个 hook 来源的会话详情：session_key 是接管的源会话键
// （服务端按它反查源行），cwd 用于选接管目标助手。
function hookDetail(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return detailRow({ source: 'hook', session_key: 'hook-claude-key', cwd: 'C:/work', state: 'idle', ...overrides })
}

describe('hook 会话只读（票 48 A）', () => {
  it('hook 会话：没有输入/发送/停止与分叉卡，给说明与“在电脑上继续”', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({ state: 'running' }))
    const wrapper = mountWorkspace()
    await flush()

    const panel = wrapper.find('[data-testid="session-chat-tab"]')
    expect(panel.exists(), '消息区照常渲染').toBe(true)
    expect(panel.classes()).toContain('session-chat--full')
    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(false)

    const readonly = wrapper.find('[data-testid="hook-readonly"]')
    expect(readonly.exists()).toBe(true)
    expect(readonly.text()).toContain('本机记录')
    expect(readonly.text()).not.toContain('hook')
    // 票 51：说明里要告诉用户这里能审批（hook 的 PreToolUse 在等答复）。
    expect(readonly.text()).toContain('批准')
    expect(wrapper.find('[data-testid="hook-continue"]').text()).toBe('在电脑上继续')
    // 历史照常拉取。
    expect(listSessionMessages).toHaveBeenCalledWith('sess-a', 0, 100)
  })

  it('代理会话不受影响：输入与发送照常，没有只读块', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="hook-readonly"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(true)
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('继续干活')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(sendSessionMessage).toHaveBeenCalledWith('sess-a', '继续干活')
  })

  it('hook 会话挂载即拉过程痕迹（GET /requests?status=done&kind=permission，上限同票 09）', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail())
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
    // 痕迹以 system 行插回消息流。
    expect(wrapper.find('[data-testid="chat-request-trace"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-request-trace"]').text()).toContain('Bash')
  })

  it('“在电脑上继续”：确认后按 mode=takeover 调续开（带签名载荷），取消不发请求', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail())
    const wrapper = mountWorkspace()
    await flush()

    // 用户取消：弹窗 reject，不发请求、不跳转。
    showConfirmDialogMock.mockRejectedValueOnce(new Error('cancel'))
    await wrapper.find('[data-testid="hook-continue"]').trigger('click')
    await flush()
    expect(showConfirmDialogMock).toHaveBeenCalledTimes(1)
    // 弹窗文案醒目写明并发写风险（票 19 方案 C 验收），并含票 22 的两条
    // 补强：①确认电脑上的 Claude（含交互窗口）已完全停止；②本机聊过的
    // 内容会进入远程对话上下文。
    const takeoverMessage = showConfirmDialogMock.mock.calls[0]![0].message as string
    expect(takeoverMessage).toContain('同时')
    expect(takeoverMessage).toContain('完全停止')
    expect(takeoverMessage).toContain('聊过的内容')
    expect(resumeAgentSession).not.toHaveBeenCalled()

    // 用户确认：以 mode=takeover 调用（原地 --resume，单线），成功 replace。
    showConfirmDialogMock.mockResolvedValueOnce('confirm')
    await wrapper.find('[data-testid="hook-continue"]').trigger('click')
    await flush()
    expect(resumeAgentSession).toHaveBeenLastCalledWith({
      agent_id: 'agent-1',
      session_id: 'hook-claude-key',
      folder: 'C:/work',
      mode: 'takeover',
      auth: undefined,
    })
    // 目标行没有 model/effort：签名载荷与请求体都不带这两个键。
    expect(commandAuthMock).toHaveBeenLastCalledWith(expect.anything(), 'session.resume', {
      cwd: 'C:/work',
      fork: false,
      session_id: 'hook-claude-key',
    })
    expect(replaceMock).toHaveBeenLastCalledWith('/chat/sess-forked')
    expect(pushMock).not.toHaveBeenCalled()
  })

  it('既有行带 model/effort：续开请求体与签名载荷都带上这两个值', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({ model: 'opus', effort: 'low' }))
    showConfirmDialogMock.mockResolvedValue('confirm')
    const wrapper = mountWorkspace()
    await flush()

    await wrapper.find('[data-testid="hook-continue"]').trigger('click')
    await flush()

    expect(commandAuthMock).toHaveBeenLastCalledWith(expect.anything(), 'session.resume', {
      cwd: 'C:/work',
      fork: false,
      session_id: 'hook-claude-key',
      model: 'opus',
      effort: 'low',
    })
    expect(resumeAgentSession).toHaveBeenLastCalledWith({
      agent_id: 'agent-1',
      session_id: 'hook-claude-key',
      folder: 'C:/work',
      mode: 'takeover',
      model: 'opus',
      effort: 'low',
      auth: undefined,
    })
  })

  it('接管失败：toast 服务端消息，停在原会话且按钮可重试', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail())
    resumeAgentSession.mockRejectedValue(new ApiError(409, 'agent_offline', '助手离线'))
    const wrapper = mountWorkspace()
    await flush()

    await wrapper.find('[data-testid="hook-continue"]').trigger('click')
    await flush()

    expect(showToastMock).toHaveBeenCalledWith('助手离线')
    expect(replaceMock).not.toHaveBeenCalled()
    // 在途结束：按钮恢复可点。
    expect(wrapper.find('[data-testid="hook-continue"]').attributes('disabled')).toBeUndefined()
  })

  it('无在线助手：动作禁用并给“不在线”提示，不调用续开', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail())
    listAgentProxies.mockResolvedValue([proxyRow({ online: false })])
    const wrapper = mountWorkspace()
    await flush()

    const button = wrapper.find('[data-testid="hook-continue"]')
    expect(button.attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="hook-continue-hint"]').text()).toContain('不在线')

    await button.trigger('click')
    await flush()
    expect(resumeAgentSession).not.toHaveBeenCalled()
  })

  // 票 50：唯一在线助手但会话目录不在它的允许范围——点击前就说清楚，
  // 不再点下去才收 409。
  it('目录不在在线助手的允许范围：动作禁用并说明（票 50）', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail()) // cwd = C:/work
    listAgentProxies.mockResolvedValue([proxyRow({ folders: ['D:/other'] })])
    const wrapper = mountWorkspace()
    await flush()

    const button = wrapper.find('[data-testid="hook-continue"]')
    expect(button.attributes('disabled')).toBeDefined()
    const hint = wrapper.find('[data-testid="hook-continue-hint"]')
    expect(hint.text()).toContain('允许的文件夹')
    expect(hint.text()).not.toContain('白名单')

    await button.trigger('click')
    await flush()
    expect(resumeAgentSession).not.toHaveBeenCalled()
  })

  it('目录在在线助手的允许范围：动作可用（票 50 ②）', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail()) // cwd = C:/work
    const wrapper = mountWorkspace() // 默认在线助手 folders=['C:/work']
    await flush()

    expect(wrapper.find('[data-testid="hook-continue"]').attributes('disabled')).toBeUndefined()
  })

  it('多个在线助手：会话目录子树命中者入选；都不命中给目标不明禁用态', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail())
    listAgentProxies.mockResolvedValue([proxyRow({ agent_id: 'agent-a', folders: ['C:/work'] }), proxyRow({ agent_id: 'agent-b', folders: ['D:/blog'] })])
    const wrapper = mountWorkspace()
    await flush()

    await wrapper.find('[data-testid="hook-continue"]').trigger('click')
    await flush()
    expect(resumeAgentSession).toHaveBeenCalledWith(expect.objectContaining({ agent_id: 'agent-a', mode: 'takeover' }))

    // 目录谁的子树都不是：无法确定目标，按钮禁用。
    getClaudeSession.mockResolvedValue(hookDetail({ id: 'sess-b', cwd: 'E:/misc' }))
    listAgentProxies.mockResolvedValue([proxyRow({ agent_id: 'agent-a', folders: ['C:/work'] }), proxyRow({ agent_id: 'agent-b', folders: ['D:/blog'] })])
    routeParams.value = { id: 'sess-b' }
    listClaudeSessions.mockResolvedValue([sessionRow({ id: 'sess-b' })])
    await flush()

    expect(wrapper.find('[data-testid="hook-continue"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="hook-continue-hint"]').exists()).toBe(true)
  })

  // 票 65：本机对话页面上的“看进展”——按本机行 ID 请远程助手只读跟随，
  // 成功后消息改从跟随行拉，页面地址不变。
  it('本机行页面点“看进展”：面板改从跟随行拉消息，详情带跟随行 ID 时初值即生效', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail({ follow_session_id: 'follow-row-0' }))
    followLocalSessionMock.mockResolvedValue({ follow_session_id: 'follow-row-1', online: true })
    const wrapper = mountWorkspace()
    await flush()

    // 详情已带 follow_session_id（之前看过进展）：挂载即按跟随行拉消息。
    expect(listSessionMessages).toHaveBeenCalledWith('follow-row-0', 0, 100)
    const viewButton = wrapper.find('[data-testid="hook-view"]')
    expect(viewButton.exists()).toBe(true)
    expect(viewButton.text()).toBe('看进展')
    expect(viewButton.attributes('disabled')).toBeUndefined()

    listSessionMessages.mockClear()
    listSessionMessages.mockResolvedValue({ messages: [], has_more: false })
    await viewButton.trigger('click')
    await flush()

    expect(followLocalSessionMock).toHaveBeenCalledWith({ agent_id: 'agent-1', local_session_id: 'sess-a' })
    expect(listSessionMessages).toHaveBeenCalledWith('follow-row-1', 0, 100)
    expect(pushMock).not.toHaveBeenCalled()
    expect(replaceMock).not.toHaveBeenCalled()
  })

  // 票 65：电脑条目的跟随行工作台——只读跟随形态（无输入框、无状态徽标与
  // 模型芯片、说明换跟随页文案）；接管命中当前行并显式重拉详情后原地变成
  // 普通远程对话。
  it('view_only 详情：只读跟随形态；接管成功后原地重拉成普通远程对话', async () => {
    stubWide(true)
    listAgentProxies.mockResolvedValue([proxyRow({ models: [{ id: 'sonnet', label: 'Sonnet' }] })])
    const viewOnlyDetail = detailRow({
      id: 'sess-a',
      source: 'agent',
      view_only: true,
      session_key: 'claude-key-a',
      cwd: 'C:/work',
      state: 'ended',
      token_name: '工作机',
    })
    const normalDetail = detailRow({
      id: 'sess-a',
      source: 'agent',
      view_only: false,
      session_key: 'claude-key-a',
      cwd: 'C:/work',
      state: 'running',
      token_name: '工作机',
    })
    // 接管成功后服务器要等代理第一次上报非 ended 状态才清 view_only：前几次
    // 重读仍回只读，之后才回可写——页面要有界地重读直到变成普通对话。
    getClaudeSession
      .mockResolvedValueOnce(viewOnlyDetail)
      .mockResolvedValueOnce(viewOnlyDetail)
      .mockResolvedValueOnce(viewOnlyDetail)
      .mockResolvedValueOnce(normalDetail)
    resumeAgentSession.mockResolvedValue({ claude_session_id: 'sess-a' })
    showConfirmDialogMock.mockResolvedValueOnce('confirm')
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-main-state"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-model-chip"]').exists()).toBe(false)
    const readonly = wrapper.find('[data-testid="hook-readonly"]')
    expect(readonly.text()).toContain('这里显示的是电脑上这条对话的最新内容')
    expect(readonly.text()).not.toContain('审批卡照旧显示')
    expect(readonly.text()).not.toContain('同意或拒绝')
    expect(readonly.text()).not.toContain('本机记录')
    expect(wrapper.find('[data-testid="hook-continue"]').attributes('disabled')).toBeUndefined()

    await wrapper.find('[data-testid="hook-continue"]').trigger('click')
    await flush()

    expect(resumeAgentSession).toHaveBeenLastCalledWith({
      agent_id: 'agent-1',
      session_id: 'claude-key-a',
      folder: 'C:/work',
      mode: 'takeover',
      auth: undefined,
    })
    expect(replaceMock).toHaveBeenLastCalledWith('/chat/sess-a')
    // 同地址 replace 不触发路由 watch：第一次重读仍只读，页面保持只读形态。
    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-main-state"]').exists()).toBe(false)

    await new Promise((resolve) => setTimeout(resolve, 550))
    await flush()
    expect(wrapper.find('[data-testid="chat-input"]').exists(), '第二次重读仍只读').toBe(false)

    await new Promise((resolve) => setTimeout(resolve, 550))
    await flush()
    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-main-state"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-model-chip"]').exists()).toBe(true)
    expect(getClaudeSession).toHaveBeenCalledTimes(4)
  })

  it('助手面板拉取失败（旧服务端 404）：动作禁用但不打断布局', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(hookDetail())
    listAgentProxies.mockResolvedValue(null)
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="hook-continue"]').attributes('disabled')).toBeDefined()
  })
})
