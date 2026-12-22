// 对话工作台用例（remote-agent 票 08 + 票 15，spec 3.5/4.4/决策 21 + 票 34
// 两行结构）：桌面（≥900px）双栏——左栏会话列表（展示名、短编号、状态点
// +词、相对时间、来源小字、当前项高亮）随点随切、右侧对话主区
// （SessionChatPanel 全高形态）；
// 窄屏单栏两态（列表 ↔ 对话，返回回列表）；列表顶部“新建远程会话”入口
// 跳回会话页签；hook 会话与代理会话同一布局（过程痕迹 + 分叉续开卡），
// 点分叉调既有 fork 续开并跳新会话行；切换会话面板重挂、流式气泡不串场。
// 端点全部 mock；宽窄断点用可换的 matchMedia 替身驱动。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ChatWorkspaceView from '@/views/ChatWorkspaceView.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { resetOpenGroupCache } from '@/components/useChatOpenGroup'
import { dispatchEvent } from '@/realtime/wiring'
import { ApiError } from '@/api/client'
import { StreamEventType } from '@/api/schema'
import type { SessionDetail, StreamEvent } from '@/api/schema'
import type { Conversation } from '@/api/conversationSchema'
import * as endpoints from '@/api/endpoints'
import { followLocalSession } from '@/api/agentFollow'
import { sayConversation } from '@/api/say'
import { listConversations } from '@/api/agentConversations'
import {
  agentMessageEvent,
  deltaEvent,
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
    created_at: '2026-01-02T00:13:00Z',
  }
}

vi.mock('@/api/endpoints', () => ({
  // 侧栏（票 45）的端点在视图级用例里也要 mock：分页页大小常量随模块一起给。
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
}))
vi.mock('@/api/agentFollow', () => ({ followLocalSession: vi.fn() }))
vi.mock('@/api/say', () => ({ sayConversation: vi.fn() }))
vi.mock('@/api/agentConversations', () => ({ listConversations: vi.fn() }))

// vant 只替身 showToast 与 showConfirmDialog（jsdom 里两者都异步挂载，节点
// 断言不稳；后者是接管确认弹窗，票 19 方案 C）：组件全量照旧装配，UI 渲染
// 不受影响，报错/确认路径断言落在调用上。
const showToastMock = vi.hoisted(() => vi.fn())
const showConfirmDialogMock = vi.hoisted(() => vi.fn())

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock, showConfirmDialog: showConfirmDialogMock }
})

const listClaudeSessions = vi.mocked(endpoints.listClaudeSessions)
const getClaudeSession = vi.mocked(endpoints.getClaudeSession)
const listSessionMessages = vi.mocked(endpoints.listSessionMessages)
const sendSessionMessage = vi.mocked(endpoints.sendSessionMessage)
const stopSession = vi.mocked(endpoints.stopSession)
const followLocalSessionMock = vi.mocked(followLocalSession)
const sayConversationMock = vi.mocked(sayConversation)
const listConversationsMock = vi.mocked(listConversations)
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

// sidebarListCalls 只数侧栏自己的列表拉取（票 68：每助手首屏 / 刷新一次
// listConversations({agent_id, limit:50})）：置顶组（open:1）与目录分页
// （folder）的查询不混进来。
function sidebarListCalls(): number {
  return listConversationsMock.mock.calls.filter(
    (call) => call[0]?.folder === undefined && call[0]?.open === undefined && call[0]?.limit === 50,
  ).length
}

let sidebarConversations: Conversation[] = []

function conversationFromSession(row: ReturnType<typeof sessionRow>, overrides: Partial<Conversation> = {}): Conversation {
  return {
    id: row.id,
    session_key: row.session_key ?? '',
    cwd: row.cwd ?? '',
    project_name: row.project_name ?? '',
    title: row.title ?? '',
    display_name: row.display_name,
    last_prompt: '',
    short_key: row.short_key,
    sub_agent: row.sub_agent,
    web_session_id: row.id,
    local_session_id: null,
    view_only: false,
    state: row.state ?? 'idle',
    pending_requests: 0,
    driver: {
      state: row.state === 'running' ? 'web_running' : 'none',
      agent_online: true,
      updated_at: row.last_event_at ?? '2026-01-02T00:00:00Z',
    },
    created_at: row.created_at ?? '2026-01-01T00:00:00Z',
    agent_id: 'agent-1',
    row_ids: [row.id],
    ...overrides,
  }
}

function stubSessions(rows: ReturnType<typeof sessionRow>[]): void {
  listClaudeSessions.mockResolvedValue(rows)
  sidebarConversations = rows.map((row) => conversationFromSession(row))
}

const { pushMock, replaceMock } = vi.hoisted(() => ({ pushMock: vi.fn(), replaceMock: vi.fn() }))

// routeParams 用 Vue ref 做可换壳：视图在 computed 里读 route.params.id
//（依赖收集），用例换成新值即模拟“导航完成”，组件随之响应。
const routeParams = ref<Record<string, unknown>>({ id: 'sess-a' })
// routeQuery 同理：票 52 修订把侧栏的助手选择放在路由（agent 参数）里，
// 用例换它即模拟进入/离开助手树。
const routeQuery = ref<Record<string, unknown>>({ agent: 'agent-1' })

// vue-router：工作台按路由参数取会话 ID，切换与返回都走 push，分叉成功
// 后跳新会话行走 replace（票 15：分叉出的会话行不该留在返回链里）。params
// 与 query 走 getter：每次读取都落到 ref 当前值，视图 computed 的依赖收集
// 才成立。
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

// 每个用例结束卸载所有挂载：视图在 computed 里读共享的路由 ref，上一个
// 用例的实例不卸载的话会响应下个用例的 beforeEach，串出消息拉取。
enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  // 侧栏的小缓存是模块级共享状态：每条用例从干净缓存开始。
  resetChatSidebarCache()
  resetOpenGroupCache()
  routeParams.value = { id: 'sess-a' }
  // 缺省落在侧栏第二层（已选中 agent-1），与既有“侧栏里有行”的用例对齐；
  // 助手列表层/抽屉的用例自行覆盖。
  routeQuery.value = { agent: 'agent-1' }
  listClaudeSessions.mockReset()
  listConversationsMock.mockReset()
  listConversationsMock.mockImplementation(async (query) => {
    if (query.open === true || query.open === 1) return { items: [], total: 0, page: 1, limit: 100 }
    const items = query.folder === undefined ? sidebarConversations : sidebarConversations.filter((item) => item.cwd === query.folder)
    return { items, total: items.length, page: query.page ?? 1, limit: query.limit ?? 50 }
  })
  getClaudeSession.mockReset()
  listSessionMessages.mockReset()
  sendSessionMessage.mockReset()
  sendSessionMessage.mockResolvedValue(undefined)
  stopSession.mockReset()
  stopSession.mockResolvedValue(undefined)
  followLocalSessionMock.mockReset()
  followLocalSessionMock.mockResolvedValue({ follow_session_id: 'follow-1', online: true })
  sayConversationMock.mockReset()
  sayConversationMock.mockResolvedValue({ route: 'web_direct', instruction: null })
  getSettings.mockReset()
  listRequestsHistory.mockReset()
  getRequestDetail.mockReset()
  submitDecision.mockReset()
  listAgentProxies.mockReset()
  resumeAgentSession.mockReset()
  listAgentFolders.mockReset()
  listResumableSessions.mockReset()
  listAgentDirs.mockReset()
  stopAllAgentSessions.mockReset()
  pushMock.mockReset()
  replaceMock.mockReset()
  showToastMock.mockReset()
  stubSessions([sessionRow()])
  getClaudeSession.mockImplementation(async (id: string) => detailRow({ id }))
  listSessionMessages.mockResolvedValue({ messages: [], has_more: false })
  // 票 09：对话面板挂载会拉设置与请求列表（默认空），用例按需覆盖。
  getSettings.mockResolvedValue({ instruction_templates: [], deny_on_timeout: true } as never)
  listRequestsHistory.mockResolvedValue({ items: [], total: 0 })
  getRequestDetail.mockRejectedValue(new Error('no detail in this test'))
  submitDecision.mockResolvedValue({ status: 'approved', response_status: 'sent' })
  // 票 15：分叉卡只对非代理会话拉代理面板（默认一个在线代理，hook 用例
  // 按需覆盖）。
  listAgentProxies.mockResolvedValue([proxyRow()])
  resumeAgentSession.mockResolvedValue({ claude_session_id: 'sess-forked' })
  // 侧栏（票 45）：默认空索引 / 空分页；子目录空页；停止全部零条。
  listAgentFolders.mockResolvedValue([])
  listResumableSessions.mockResolvedValue({ items: [], total: 0, offset: 0, limit: 50 })
  listAgentDirs.mockResolvedValue({ items: [], total: 0, offset: 0, limit: 50 })
  stopAllAgentSessions.mockResolvedValue({ stopped: 0 })
})

afterEach(() => {
  vi.unstubAllGlobals()
})

// 对话页状态词、输入框形态、动作区与全屏入口（票 68 从主 spec 拆出）。
describe('对话页状态词、输入框与动作区（票 68）', () => {

  // —— ui 评审修复 4【中】：主区头部状态感知 ——

  it('主区头部：标题只留展示名，短编号降级成 meta 小字 + 状态词（票 34/68）', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()

    // 短编号不再与标题同级：标题是纯展示名，短编号挪到头部 meta 小字。
    const headerTitle = wrapper.find('.app-header__title')
    expect(headerTitle.text()).toBe('hermes')
    const key = wrapper.find('[data-testid="chat-main-key"]')
    expect(key.exists(), '短编号 meta 小字要在场').toBe(true)
    expect(key.text()).toBe('c3d4')
    const badge = wrapper.find('[data-testid="chat-main-state"]')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toBe('网页上在跑')
  })

  it('头部状态词与列表同一套：四种驱动状态各自成词，旧服务端未知状态不给徽标', async () => {
    stubWide(true)
    const cases: Array<[string, string]> = [
      ['local_running', '电脑上在跑'],
      ['local_waiting', '电脑上在等你回话'],
      ['web_running', '网页上在跑'],
      ['none', '没在跑'],
    ]
    for (const [state, text] of cases) {
      getClaudeSession.mockImplementation(async (id: string) => detailRow({
        id,
        conversation: conversationFor(detailRow({ id }), {
          driver: { state: state as Conversation['driver']['state'], agent_online: true, updated_at: '' },
        }),
      }))
      const wrapper = mountWorkspace()
      await flush()
      expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe(text)
      wrapper.unmount()
    }

    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'weird', conversation: null }))
    const unknown = mountWorkspace()
    await flush()
    expect(unknown.find('[data-testid="chat-main-state"]').exists()).toBe(false)
  })

  // 票 68：助手离线时禁用“在网页上继续”；票 71 B 起说明收敛成输入框上方
  // 一行小提示，下方不再有大说明行；输入框里的服务端白话保留（主动点击
  // 仍会被 409 告知）。
  it('远程助手离线：输入框上方一行小提示，下方不再有大说明，输入框禁用', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({
      state: 'ended',
      source: 'agent',
      conversation: conversationFor(detailRow({ state: 'ended', source: 'agent' }), {
        driver: { state: 'none', agent_online: false, updated_at: '' },
      }),
    }))
    const wrapper = mountWorkspace()
    await flush()

    // 上方恰好一行小提示（复用离线文案键）；ChatComposerNotes 的同义离线
    // 行不再重复渲染。
    const hints = wrapper.findAll('[data-testid="composer-hint"]')
    expect(hints, '发不了话的形态上方恰好一行小提示').toHaveLength(1)
    expect(hints[0]!.text()).toBe('电脑上的远程助手不在线，恢复后才能在网页上继续或留话')
    expect(wrapper.find('[data-testid="chat-agent-offline"]').exists(), 'ChatComposerNotes 的离线行不再重复').toBe(false)
    // 下方不再有大说明行。
    expect(wrapper.find('[data-testid="conversation-offline"]').exists()).toBe(false)
    // 输入框禁用照旧；统一占位不随形态变化（票 73）。
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('placeholder')).toBe('输入消息，随时发送')
    expect(wrapper.find('[data-testid="chat-ended"]').exists()).toBe(false)
  })

  it('本机行电脑上在跑：统一输入框在场且可用，不再有插话输入框；新服务端不禁用 noHook', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({
      state: 'running',
      source: 'hook',
      conversation: conversationFor(detailRow({ state: 'running', source: 'hook' }), {
        web_session_id: null,
        local_session_id: 'sess-a',
        row_ids: ['sess-a'],
        driver: { state: 'local_running', agent_online: true, updated_at: '' },
      }),
    }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-input"]').exists(), '所有状态同一个输入框').toBe(true)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="interject-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="interject-composer"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="composer-hint"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('电脑上在跑')
  })

  it('未选会话：主区无头部，不给徽标', async () => {
    stubWide(true)
    routeParams.value = {}
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('.app-header__title').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-main-state"]').exists()).toBe(false)
  })

  it('短编号为空：头部只给标题，meta 小字不渲染', async () => {
    stubWide(true)
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, short_key: '' }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('.app-header__title').text()).toBe('hermes')
    expect(wrapper.find('[data-testid="chat-main-key"]').exists()).toBe(false)
  })

  // —— ui 评审修复 5①：steering 提示只在 running 为真时显示。传递链本身
  // 无误（state === 'running'），真因是工作台的详情快照只拉一次：服务端
  // 不发 session.updated，一轮结束（running→idle）web 无从知晓，steering
  // 便常驻。修复=agent.message（终稿落库）与 turn_finished 提醒（本会话）
  // 触发详情静默刷新，列表徽标同拍保真。 ---

  it('轮次信号触发详情静默刷新：空闲后状态词收敛，面板不重挂', async () => {
    stubWide(true)
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'running' }))
    const wrapper = mountWorkspace()
    await flush()
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('网页上在跑')

    // 一轮结束：终稿落库（agent.message），此刻详情已是 idle。
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'idle' }))
    dispatchEvent(agentMessageEvent('sess-a', 1))
    await flush()

    expect(getClaudeSession).toHaveBeenLastCalledWith('sess-a')
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('没在跑')
    // 静默刷新不清快照：面板不闪 loading/错误态（不重挂）。
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(true)
    expect(wrapper.find('.van-loading').exists()).toBe(false)
    // 列表徽标同拍保真。
    expect(sidebarListCalls()).toBe(2)
  })

  // 评审：/chat 没有打开的对话时 listVersion 从不 +1，侧栏徽标永远不更新。
// 列表态下任何 agent.message / 一轮结束提醒都应触发侧栏重拉第一页。
  it('列表态（/chat）下轮次信号也刷新侧栏：agent.message 与一轮结束提醒', async () => {
    stubWide(true)
    routeParams.value = {}
    const wrapper = mountWorkspace()
    await flush()
    expect(sidebarListCalls()).toBe(1)

    dispatchEvent(agentMessageEvent('sess-a', 1))
    await flush()
    expect(sidebarListCalls(), 'agent.message 让侧栏重拉第一页').toBe(2)

    dispatchEvent({
      seq: 5,
      type: StreamEventType.NoticeCreated,
      ref_id: 'notice-1',
      payload: { kind: 'turn_finished', session: { id: 'sess-a', display_name: 'hermes', short_key: 'c3d4', sub_agent: false, exists: true } },
      created_at: '2026-01-02T00:12:00Z',
    })
    await flush()
    expect(sidebarListCalls(), '一轮结束提醒也算').toBe(3)

    // 票 68：hook 上报建出/更新会话时服务端发 session.updated，列表静默重拉。
    dispatchEvent(sessionUpdatedEvent('sess-a', 6))
    await flush()
    expect(sidebarListCalls(), 'session.updated 也让侧栏重拉').toBe(4)
    expect(wrapper.find('[data-testid="chat-pick-empty"]').exists()).toBe(true)
  })

  it('其它会话的 agent.message 与无关事件不触发本工作台刷新', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()
    const detailCalls = getClaudeSession.mock.calls.length
    const listCalls = listConversationsMock.mock.calls.length

    dispatchEvent(agentMessageEvent('other-sess', 2))
    dispatchEvent({ seq: 3, type: StreamEventType.AgentDelta, ref_id: 'sess-a', payload: { claude_session_id: 'sess-a', block_index: 0, text: 'x' }, created_at: '2026-01-02T00:10:00Z' })
    await flush()

    expect(getClaudeSession.mock.calls.length).toBe(detailCalls)
    expect(listConversationsMock.mock.calls.length).toBe(listCalls)
  })

  it('turn_finished 提醒（本会话）也触发刷新：终稿缺席时仍收敛', async () => {
    stubWide(true)
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'running' }))
    const wrapper = mountWorkspace()
    await flush()

    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'idle' }))
    dispatchEvent({
      seq: 5,
      type: StreamEventType.NoticeCreated,
      ref_id: 'notice-1',
      payload: { kind: 'turn_finished', session: { id: 'sess-a', display_name: 'hermes', short_key: 'c3d4', sub_agent: false, exists: true } },
      created_at: '2026-01-02T00:12:00Z',
    })
    await flush()

    expect(getClaudeSession).toHaveBeenLastCalledWith('sess-a')
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('没在跑')
  })

  it('静默刷新失败：保留旧详情不闪错误态，轻提示一次', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()

    getClaudeSession.mockRejectedValueOnce(new ApiError(500, 'internal', 'boom'))
    dispatchEvent(agentMessageEvent('sess-a', 2))
    await flush()

    // 旧快照仍在：面板还在，且没有把错误态拉进主区；失败经 toast 轻提示
    // （不静默吞掉）。
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-session-error"]').exists()).toBe(false)
    expect(showToastMock).toHaveBeenCalledWith('boom')
  })

  // —— 票 68：规范行 ID 跳转、三种输入框、在电脑上继续/复制一份继续 ——

  it('任一成员行打开后跳到规范地址（conversation.id 与当前地址不同）', async () => {
    stubWide(true)
    routeParams.value = { id: 'local-a' }
    getClaudeSession.mockResolvedValue(detailRow({
      id: 'local-a',
      source: 'hook',
      conversation: conversationFor(detailRow({ id: 'local-a', source: 'hook' }), {
        id: 'web-a',
        web_session_id: 'web-a',
        local_session_id: 'local-a',
        row_ids: ['web-a', 'local-a'],
        driver: { state: 'none', agent_online: true, updated_at: '' },
      }),
    }))
    mountWorkspace()
    await flush()

    expect(replaceMock).toHaveBeenCalledWith({ path: '/chat/web-a', query: { agent: 'agent-1' } })
  })

  it('都没在跑：统一占位与发送键文案，复制一份继续在头部“⋯”菜单；发送走统一 say', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({
      state: 'idle',
      conversation: conversationFor(detailRow({ state: 'idle' }), {
        driver: { state: 'none', agent_online: true, updated_at: '' },
      }),
    }))
    const wrapper = mountWorkspace()
    await flush()

    const textarea = wrapper.find('[data-testid="chat-input"] textarea')
    expect(textarea.exists()).toBe(true)
    expect(textarea.attributes('placeholder')).toBe('输入消息，随时发送')
    const send = wrapper.find('[data-testid="chat-send"]')
    expect(send.attributes('aria-label')).toBe('发送')
    expect(send.attributes('title')).toBe('发送')
    // 底部动作区退场；复制一份继续在页头菜单里。
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="conversation-fork"]').exists()).toBe(false)
    const menu = wrapper.find('[data-testid="chat-header-menu"]')
    expect(menu.exists(), '页头“⋯”菜单在场').toBe(true)
    await menu.trigger('click')
    expect(wrapper.find('[data-testid="menu-fork"]').text()).toBe('复制一份继续')
    expect(wrapper.find('[data-testid="menu-continue-computer"]').exists()).toBe(false)
    await menu.trigger('click')
    // 能发送的形态不给小提示。
    expect(wrapper.find('[data-testid="composer-hint"]').exists()).toBe(false)

    await textarea.setValue('接着聊')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(sayConversationMock).toHaveBeenCalledWith('sess-a', expect.objectContaining({ text: '接着聊' }))
  })

  it('都没有网页行：先建跟随行再由统一 say 发往跟随行', async () => {
    stubWide(true)
    routeParams.value = { id: 'local-a' }
    getClaudeSession.mockResolvedValue(detailRow({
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
    }))
    const wrapper = mountWorkspace()
    await flush()

    await wrapper.find('[data-testid="chat-input"] textarea').setValue('从网页接着聊')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    expect(followLocalSessionMock).toHaveBeenCalledWith({ agent_id: 'agent-1', local_session_id: 'local-a' })
    expect(sayConversationMock).toHaveBeenCalledWith(
      'local-a',
      expect.objectContaining({ text: '从网页接着聊', local_session_id: 'local-a' }),
    )
    expect(sendSessionMessage).not.toHaveBeenCalled()
  })

  it('没有可用助手（noAgent）：统一输入框禁用 + 上方一行小提示，下方无动作区', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({
      state: 'idle',
      source: 'hook',
      conversation: conversationFor(detailRow({ state: 'idle', source: 'hook' }), {
        web_session_id: null,
        agent_id: null,
        local_session_id: 'sess-a',
        row_ids: ['sess-a'],
        driver: { state: 'none', agent_online: false, updated_at: '' },
      }),
    }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-input"]').exists(), '统一输入框仍在').toBe(true)
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="chat-send"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="interject-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="composer-hint"]').text()).toContain('不能在网页上继续')
    expect(wrapper.find('[data-testid="composer-line"]').exists(), '提示在输入框上方一行内').toBe(true)
  })

  it('网页上在跑：统一输入框发话走 say，“在电脑上继续”在头部菜单里确认后结束网页进程并提示', async () => {
    stubWide(true)
    showConfirmDialogMock.mockResolvedValue('confirm')
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('placeholder')).toBe('输入消息，随时发送')
    // 底部没有动作区；“在电脑上继续”在头部“⋯”菜单。
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="conversation-continue-computer"]').exists()).toBe(false)
    const menu = wrapper.find('[data-testid="chat-header-menu"]')
    await menu.trigger('click')
    const button = wrapper.find('[data-testid="menu-continue-computer"]')
    expect(button.text()).toBe('在电脑上继续')
    await button.trigger('click')
    await flush()

    expect(stopSession).toHaveBeenCalledWith('sess-a')
    expect(showToastMock).toHaveBeenCalledWith('网页这边已结束；在电脑上重新打开这条对话即可继续')

    await wrapper.find('[data-testid="chat-input"] textarea').setValue('继续干活')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(sayConversationMock).toHaveBeenCalledWith('sess-a', expect.objectContaining({ text: '继续干活' }))
  })

  it('所有驱动状态同一个 chat-input/chat-send；没有 interject-composer 与底部动作区', async () => {
    stubWide(true)
    const states: Conversation['driver']['state'][] = ['local_running', 'local_waiting', 'web_running', 'none']
    for (const state of states) {
      getClaudeSession.mockResolvedValue(detailRow({
        conversation: conversationFor(detailRow(), {
          driver: { state, agent_online: true, updated_at: '' },
        }),
      }))
      const wrapper = mountWorkspace()
      await flush()
      expect(wrapper.find('[data-testid="chat-input"]').exists(), `${state}: 统一输入框`).toBe(true)
      expect(wrapper.find('[data-testid="chat-send"]').exists(), `${state}: 同发送键`).toBe(true)
      expect(wrapper.find('[data-testid="interject-composer"]').exists(), `${state}: 无插话输入框`).toBe(false)
      expect(wrapper.find('[data-testid="conversation-actions"]').exists(), `${state}: 无底部动作区`).toBe(false)
      expect(wrapper.find('[data-testid="composer-hint"]').exists(), `${state}: 可发时无原因行`).toBe(false)
      wrapper.unmount()
    }
  })

  it('布局约束：输入框是输入区最后一个元素，下面没有动作区/提示行兄弟节点', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()
    const composer = wrapper.find('.session-chat__composer')
    const children = [...composer.element.children]
    expect(children.length).toBeGreaterThan(0)
    expect(children[children.length - 1]!.classList.contains('chat-composer')).toBe(true)
    const input = wrapper.find('[data-testid="chat-input"]')
    expect(input.exists()).toBe(true)
    const after = [...composer.element.children].slice(composer.element.children.length - 1)
    expect(after).toHaveLength(1)
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(false)
  })

  })

// —— 对话页的全屏入口（票 61）：页头按钮改由 AppHeader 默认提供
//    （testid=app-fullscreen），旧页头自带的 chat-toggle-fullscreen 退场；
//    桌面双栏侧栏常驻、头部按钮关掉，同屏恰好一个可见的全屏钮。按钮不再
//    随环境隐藏：不支持时照样渲染、点击出白话说明；图标必须是真画出来的
//    内联 SVG。短编号/状态徽标等既有要素不被挤掉。 ——
describe('对话页全屏入口（AppHeader 提供，票 61）', () => {
  // 与侧栏用例同口径：jsdom 缺省不带全屏能力（fullscreenEnabled 删除后为假）。
  afterEach(() => {
    delete (document as unknown as Record<string, unknown>).fullscreenEnabled
    delete (document as unknown as Record<string, unknown>).fullscreenElement
    delete (document.documentElement as unknown as Record<string, unknown>).requestFullscreen
  })

  it('窄屏对话态：页头 app-fullscreen 在场且 SVG 在场，点击请求全屏', async () => {
    stubWide(false)
    const request = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(document, 'fullscreenEnabled', { value: true, configurable: true })
    Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
    Object.defineProperty(document.documentElement, 'requestFullscreen', { value: request, configurable: true })
    const wrapper = mountWorkspace()
    await flush()

    const button = wrapper.find('[data-testid="app-fullscreen"]')
    expect(button.exists()).toBe(true)
    expect(button.element.querySelector('svg'), '图标真的画出来').not.toBeNull()
    expect(button.attributes('aria-pressed')).toBe('false')
    expect(button.attributes('aria-label')).toBe('全屏')
    // 旧页头自带的按钮退场，避免同屏两个。
    expect(wrapper.find('[data-testid="chat-toggle-fullscreen"]').exists()).toBe(false)
    // 既有要素不被挤掉：短编号 meta 小字与状态徽标照常在场。
    expect(wrapper.find('[data-testid="chat-main-key"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-main-state"]').exists()).toBe(true)
    await button.trigger('click')
    await flush()
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('不支持全屏的环境：按钮仍渲染且 SVG 在场，点击给白话说明，不产生全屏请求', async () => {
    stubWide(false)
    const request = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(document.documentElement, 'requestFullscreen', { value: request, configurable: true })
    // fullscreenEnabled 缺省为假：即不支持环境（iOS Safari 同口径）。
    const wrapper = mountWorkspace()
    await flush()

    const button = wrapper.find('[data-testid="app-fullscreen"]')
    expect(button.exists(), '按钮照常渲染（不再隐藏）').toBe(true)
    expect(button.element.querySelector('svg')).not.toBeNull()
    await button.trigger('click')
    expect(showToastMock, '点击给一句白话说明，不静默').toHaveBeenCalledTimes(1)
    expect(request).not.toHaveBeenCalled()
  })

  it('全屏中：页头按钮转“退出全屏”（aria-pressed 与文案随状态）', async () => {
    stubWide(false)
    Object.defineProperty(document, 'fullscreenEnabled', { value: true, configurable: true })
    Object.defineProperty(document.documentElement, 'requestFullscreen', { value: vi.fn().mockResolvedValue(undefined), configurable: true })
    Object.defineProperty(document, 'fullscreenElement', { value: document.body, configurable: true })
    const wrapper = mountWorkspace()
    await flush()

    const button = wrapper.find('[data-testid="app-fullscreen"]')
    expect(button.exists()).toBe(true)
    expect(button.attributes('aria-pressed')).toBe('true')
    expect(button.attributes('aria-label')).toBe('退出全屏')
    expect(button.attributes('title')).toBe('退出全屏')
  })

  it('全屏时工作台挂 chat-workspace--fullscreen 类，退出即摘（票 71 A）', async () => {
    stubWide(true)
    Object.defineProperty(document, 'fullscreenEnabled', { value: true, configurable: true })
    Object.defineProperty(document.documentElement, 'requestFullscreen', { value: vi.fn().mockResolvedValue(undefined), configurable: true })
    Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
    const wrapper = mountWorkspace()
    await flush()
    expect(wrapper.find('[data-testid="chat-workspace"]').classes()).not.toContain('chat-workspace--fullscreen')

    Object.defineProperty(document, 'fullscreenElement', { value: document.body, configurable: true })
    document.dispatchEvent(new Event('fullscreenchange'))
    await flush()
    expect(wrapper.find('[data-testid="chat-workspace"]').classes()).toContain('chat-workspace--fullscreen')

    Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
    document.dispatchEvent(new Event('fullscreenchange'))
    await flush()
    expect(wrapper.find('[data-testid="chat-workspace"]').classes()).not.toContain('chat-workspace--fullscreen')
  })

  it('桌面双栏：页头不带全屏钮，侧栏可见的全屏按钮恰好一个（票 61 审查）', async () => {
    stubWide(true)
    Object.defineProperty(document, 'fullscreenEnabled', { value: true, configurable: true })
    Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
    Object.defineProperty(document.documentElement, 'requestFullscreen', { value: vi.fn().mockResolvedValue(undefined), configurable: true })
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="app-fullscreen"]').exists()).toBe(false)
    // 侧栏只保留标题栏那一颗：第二层头部不再放全屏钮，桌面与窄屏都同屏
    // 恰好一颗（进入助手后两层头部上下叠着，第二颗会撞车）。
    const buttons = wrapper.findAll('button.chat-fullscreen')
    expect(buttons, '侧栏可见的全屏按钮恰好一个').toHaveLength(1)
    expect(buttons[0]!.attributes('data-testid')).toBe('chat-fullscreen')
  })
})
