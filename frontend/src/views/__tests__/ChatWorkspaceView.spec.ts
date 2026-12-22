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

describe('ChatWorkspaceView 会话工作台（票 08）', () => {
  // 票 52 修订 ⑦：深链 /chat?agent=x 直接进入该助手的树（第二层）。
  it('深链 agent 参数：侧栏直接落在该助手的树', async () => {
    stubWide(true)
    routeQuery.value = { agent: 'agent-1' }
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-agent-list"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-agent-title"]').text()).toBe('工作机')
  })

  // 票 52 修订 ①⑧：第一层是助手列表（含离线、单助手也不跳过）；点行把
  // 助手选进路由，返回行把参数去掉——层级只由路由决定。
  it('助手列表层：点进入路由加 agent 参数，返回去掉参数', async () => {
    stubWide(true)
    routeQuery.value = {}
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.findAll('[data-testid="chat-agent-row"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="chat-tree"]').exists()).toBe(false)
    expect(listAgentFolders, '第一层不取文件夹索引').not.toHaveBeenCalled()

    await wrapper.find('[data-testid="chat-agent-row"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith({ query: { agent: 'agent-1' } })

    // 模拟路由完成：进入该助手的树。
    routeQuery.value = { agent: 'agent-1' }
    await flush()
    expect(wrapper.find('[data-testid="chat-agent-title"]').text()).toBe('工作机')
    expect(listAgentFolders).toHaveBeenCalledWith('agent-1')

    await wrapper.find('[data-testid="chat-agent-back"]').trigger('click')
    expect(replaceMock).toHaveBeenCalledWith({ query: {} })
  })

  // 票 55 修订：桌面不再三栏——侧栏内部与手机一样是两层钻取（助手列表 →
  // 该助手的树，带返回）。宽屏不会自动选助手、也不会 replace 路由。
  it('桌面也是两级钻取：助手列表层不自动进树，点行后树层带返回', async () => {
    stubWide(true)
    listAgentProxies.mockResolvedValue([
      proxyRow({ agent_id: 'agent-1', name: '工作机' }),
      proxyRow({ agent_id: 'agent-2', name: '备用机' }),
    ])
    window.localStorage.setItem('hermes.chat.agent', 'agent-2')
    routeQuery.value = {}
    const wrapper = mountWorkspace()
    await flush()

    // 宽屏停在第一层：不自动选中、不 replace 路由。
    expect(replaceMock).not.toHaveBeenCalled()
    expect(wrapper.findAll('[data-testid="chat-agent-row"]')).toHaveLength(2)
    expect(wrapper.find('[data-testid="chat-tree"]').exists()).toBe(false)
    window.localStorage.removeItem('hermes.chat.agent')

    // 点行进入该助手的树（push 进路由）；助手列表退场，树层有返回行。
    await wrapper.find('[data-testid="chat-agent-row"][data-agent-id="agent-2"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith({ query: { agent: 'agent-2' } })
    routeQuery.value = { agent: 'agent-2' }
    await flush()
    expect(wrapper.find('[data-testid="chat-agent-list"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-tree"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-agent-back"]').exists()).toBe(true)
  })

  it('桌面双栏：聊天侧栏（标题、树）与对话并排，当前会话高亮', async () => {
    stubWide(true)
    stubSessions([sessionRow({ id: 'sess-a' }), sessionRow({ id: 'sess-b', display_name: 'blog' })])
    const wrapper = mountWorkspace()
    await flush()

    // 侧栏是完整的一列：标题“对话”、文件夹树（票 45；票 68 去掉页签）。
    const side = wrapper.find('[data-testid="chat-side"]')
    expect(side.exists()).toBe(true)
    expect(side.find('[data-testid="chat-sidebar-title"]').text()).toBe('对话')
    expect(side.find('[data-testid="chat-tree"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-open-sidebar"]').exists(), '宽屏不渲染列表按钮').toBe(false)

    // 无目录的已知行落在“未知目录”兜底节点里（默认展开），当前会话高亮。
    const current = wrapper.find('[data-testid="chat-row"][data-session-id="sess-a"]')
    expect(current.exists()).toBe(true)
    expect(current.attributes('data-active')).toBe('true')
    expect(wrapper.find('[data-testid="chat-row"][data-session-id="sess-b"]').attributes('data-active')).toBe('false')
    // 票 55：行内不再有状态词——运行中用跳动圆点表达。
    expect(current.attributes('data-running')).toBe('true')
    expect(current.find('[data-testid="chat-row-dot"]').exists()).toBe(true)
  })

  it('桌面点侧栏已知行：直接进入 /chat/{id}（评审：已知行不再多一次面板），面板按新会话重挂', async () => {
    stubWide(true)
    stubSessions([sessionRow(), sessionRow({ id: 'sess-b', display_name: 'blog' })])
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(true)
    expect(listSessionMessages).toHaveBeenCalledWith('sess-a', 0, 100)

    await wrapper.find('[data-testid="chat-row"][data-session-id="sess-b"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="chat-action-panel"]').exists(), '已知行不弹面板').toBe(false)
    expect(pushMock).toHaveBeenCalledWith('/chat/sess-b')

    // 路由参数变化（mock 壳换值模拟导航完成）：详情按新会话重拉，面板以
    // :key 重挂——切回时是干净的流式状态，不串场。
    routeParams.value = { id: 'sess-b' }
    await flush()
    expect(getClaudeSession).toHaveBeenCalledWith('sess-b')
    expect(listSessionMessages).toHaveBeenCalledWith('sess-b', 0, 100)
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-testid="chat-streaming"]')).toHaveLength(0)
  })

  // 票 45 的核心回归：后退之后页面残缺（标题、页签、树消失）的根因是
  // 页内层级状态；现在列表只由路由决定——从对话回到 /chat，侧栏是完整
  // 重新渲染的一列。
  // 窄屏（手机）是用户实际踩坑的形态：返回键把 /chat/x 换回 /chat，侧栏
  // 重新挂载——标题、页签、树必须都在（票 45 验收 ⑦）。
  it('窄屏从对话返回 /chat：侧栏重新渲染且完整（标题、页签、树）', async () => {
    stubWide(false)
    const wrapper = mountWorkspace()
    await flush()
    expect(wrapper.find('[data-testid="chat-side"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(true)

    routeParams.value = {}
    await flush()

    const side = wrapper.find('[data-testid="chat-side"]')
    expect(side.exists()).toBe(true)
    expect(side.find('[data-testid="chat-sidebar-title"]').text()).toBe('对话')
    expect(side.find('[data-testid="chat-tree"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(false)
  })

  it('从对话返回列表（/chat/x → /chat）：侧栏完整，标题、树都在', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(true)

    routeParams.value = {}
    await flush()

    expect(wrapper.find('[data-testid="chat-main"]').find('[data-testid="chat-pick-empty"]').exists()).toBe(true)
    const side = wrapper.find('[data-testid="chat-side"]')
    expect(side.exists()).toBe(true)
    expect(side.find('[data-testid="chat-sidebar-title"]').text()).toBe('对话')
    expect(side.find('[data-testid="chat-tree"]').exists()).toBe(true)
    expect(side.find('[data-testid="chat-folder"]').exists()).toBe(true)
  })

  it('切换会话时流式气泡清空，不把上一会话的流带进新会话', async () => {
    stubWide(true)
    stubSessions([sessionRow(), sessionRow({ id: 'sess-b', display_name: 'blog' })])
    const wrapper = mountWorkspace()
    await flush()

    dispatchEvent(deltaEvent('sess-a', 1))
    await flush()
    expect(wrapper.findAll('[data-testid="chat-streaming"]')).toHaveLength(1)

    routeParams.value = { id: 'sess-b' }
    await flush()
    expect(wrapper.findAll('[data-testid="chat-streaming"]')).toHaveLength(0)
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(true)
  })

  it('对话面板以全高形态挂载（工作台 flex:1 样式类）', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()

    const panel = wrapper.find('[data-testid="session-chat-tab"]')
    expect(panel.exists()).toBe(true)
    expect(panel.classes()).toContain('session-chat--full')
  })

  // 票 53：窄屏对话页左侧的“列表”按钮拉出侧栏抽屉；首次点击前侧栏不挂载。
  it('窄屏选中会话：只显示对话态，左侧“列表”按钮拉出抽屉', async () => {
    stubWide(false)
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-side"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(true)
    // 返回键保留（离开对话回 /chat），旁边新增“列表”抽屉按钮。
    expect(wrapper.find('[data-testid="header-back"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-open-sidebar"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-drawer"]').exists(), '首次点击前抽屉不挂载').toBe(false)

    await wrapper.find('[data-testid="chat-open-sidebar"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="chat-drawer"]').attributes('style') ?? '').not.toContain('display: none')
    expect(wrapper.find('[data-testid="chat-side"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-side"] [data-testid="chat-sidebar-title"]').text()).toBe('对话')

    // 返回键仍离开对话回列表（深链/系统返回的兜底）。
    await wrapper.find('[data-testid="header-back"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/chat')
  })

  // 票 53 ③：抽屉里选一条会话——抽屉关闭并切到该会话。
  it('抽屉里选会话：关抽屉并切到该会话', async () => {
    stubWide(false)
    stubSessions([sessionRow(), sessionRow({ id: 'sess-b', display_name: 'blog' })])
    const wrapper = mountWorkspace()
    await flush()
    await wrapper.find('[data-testid="chat-open-sidebar"]').trigger('click')
    await flush()

    await wrapper.find('[data-testid="chat-row"][data-session-id="sess-b"]').trigger('click')
    await flush()

    expect(pushMock).toHaveBeenCalledWith('/chat/sess-b')
    expect(wrapper.find('[data-testid="chat-drawer"]').attributes('style')).toContain('display: none')
  })

  // 票 53 ④：关闭抽屉（遮罩）不改变路由，留在当前对话。
  it('关闭抽屉不改变路由；遮罩点一下即收起', async () => {
    stubWide(false)
    const wrapper = mountWorkspace()
    await flush()
    await wrapper.find('[data-testid="chat-open-sidebar"]').trigger('click')
    await flush()

    await wrapper.find('[data-testid="chat-drawer-overlay"]').trigger('click')
    await flush()

    expect(pushMock).not.toHaveBeenCalled()
    expect(replaceMock).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="chat-drawer"]').attributes('style')).toContain('display: none')
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists(), '对话还在').toBe(true)
  })

  // 票 53 ⑥：抽屉打开两次不重复取数——同一个侧栏实例（v-show）复用状态。
  it('抽屉开两次不重复请求', async () => {
    stubWide(false)
    const wrapper = mountWorkspace()
    await flush()
    await wrapper.find('[data-testid="chat-open-sidebar"]').trigger('click')
    await flush()
    const sessionCalls = listConversationsMock.mock.calls.length
    const agentCalls = listAgentProxies.mock.calls.length

    await wrapper.find('[data-testid="chat-open-sidebar"]').trigger('click') // 关
    await flush()
    await wrapper.find('[data-testid="chat-open-sidebar"]').trigger('click') // 再开
    await flush()

    expect(listConversationsMock.mock.calls.length).toBe(sessionCalls)
    expect(listAgentProxies.mock.calls.length).toBe(agentCalls)
    expect(wrapper.find('[data-testid="chat-drawer"]').attributes('style') ?? '').not.toContain('display: none')
  })

  it('窄屏未选会话（/chat）：侧栏占满整幅（标题、树），主区不渲染', async () => {
    stubWide(false)
    routeParams.value = {}
    const wrapper = mountWorkspace()
    await flush()

    const side = wrapper.find('[data-testid="chat-side"]')
    expect(side.exists()).toBe(true)
    expect(side.find('[data-testid="chat-sidebar-title"]').text()).toBe('对话')
    expect(side.find('[data-testid="chat-tree"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(false)
    // 票 45：页内没有返回箭头/层级——列表就是路由根 /chat。
    expect(wrapper.find('[data-testid="chat-side-back"]').exists()).toBe(false)
  })

  it('桌面未选会话（/chat）：双栏都在，主区给选择提示', async () => {
    stubWide(true)
    routeParams.value = {}
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-side"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-pick-empty"]').text()).toContain('选一个对话')
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(false)
  })

  it('侧栏“新对话”入口打开面板（不再跳去另一张列表页）', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()

    const entry = wrapper.find('[data-testid="chat-new-session"]')
    expect(entry.text()).toBe('新对话')
    await entry.trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="chat-new-panel"]').exists()).toBe(true)
    expect(pushMock, '开面板不导航').not.toHaveBeenCalled()
  })

  it('会话不存在（404）：主区明确空态', async () => {
    stubWide(true)
    getClaudeSession.mockRejectedValue(new ApiError(404, 'session_not_found', 'not found'))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('会话不存在')
  })
})

// —— 票 72：对话页名字统一规则——显式标题 → conversation.last_prompt →
// 原有回退（展示名）；头部长文本单行省略并带 title 全文；侧栏行同源。 ——
describe('ChatWorkspaceView 对话名字（票 72）', () => {
  function detailWithPrompt(lastPrompt: string, overrides: Partial<SessionDetail> = {}): SessionDetail {
    const base = detailRow(overrides)
    return { ...base, conversation: conversationFor(base, { title: base.title ?? '', last_prompt: lastPrompt }) }
  }

  it('头部无标题时显示 conversation.last_prompt，长文本带 title 属性', async () => {
    stubWide(true)
    const prompt = `${'长'.repeat(120)}…`
    getClaudeSession.mockResolvedValue(detailWithPrompt(prompt))
    const wrapper = mountWorkspace()
    await flush()

    const title = wrapper.find('.app-header__title')
    expect(title.text()).toBe(prompt)
    expect(title.attributes('title')).toBe(prompt)
  })

  it('头部有显式标题时标题优先于 last_prompt', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(
      detailWithPrompt('最后一条提问', { title: '我的标题', display_name: '我的标题' }),
    )
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('.app-header__title').text()).toBe('我的标题')
  })

  it('头部 last_prompt 为空时回退展示名', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('.app-header__title').text()).toBe('hermes')
  })

  it('侧栏行无标题时显示 last_prompt，长文本单行截断且 title 为全文', async () => {
    stubWide(true)
    const prompt = `${'长'.repeat(120)}…`
    sidebarConversations = [
      conversationFromSession(sessionRow({ id: 'sess-a', title: '', display_name: 'hermes' }), { last_prompt: prompt }),
    ]
    const wrapper = mountWorkspace()
    await flush()

    const name = wrapper.find('[data-testid="chat-row"][data-session-id="sess-a"] [data-testid="chat-row-name"]')
    expect(name.exists()).toBe(true)
    expect(name.text()).toBe(prompt)
    expect(name.attributes('title')).toBe(prompt)
    expect(name.classes()).toContain('chat-row__title')
  })

  it('轮次信号刷新详情与列表：头部与侧栏行名字随 last_prompt 更新', async () => {
    stubWide(true)
    let prompt = '第一个问题'
    getClaudeSession.mockImplementation(async (id: string) => {
      const base = detailRow({ id, title: '', display_name: 'hermes' })
      return { ...base, conversation: conversationFor(base, { last_prompt: prompt }) }
    })
    sidebarConversations = [
      conversationFromSession(sessionRow({ id: 'sess-a', title: '', display_name: 'hermes' }), { last_prompt: prompt }),
    ]
    const wrapper = mountWorkspace()
    await flush()
    expect(wrapper.find('.app-header__title').text()).toBe('第一个问题')
    expect(
      wrapper.find('[data-testid="chat-row"][data-session-id="sess-a"] [data-testid="chat-row-name"]').text(),
    ).toBe('第一个问题')

    prompt = '第二个问题'
    sidebarConversations = [
      conversationFromSession(sessionRow({ id: 'sess-a', title: '', display_name: 'hermes' }), { last_prompt: prompt }),
    ]
    dispatchEvent(agentMessageEvent('sess-a', 40))
    await flush()

    expect(wrapper.find('.app-header__title').text()).toBe('第二个问题')
    expect(
      wrapper.find('[data-testid="chat-row"][data-session-id="sess-a"] [data-testid="chat-row-name"]').text(),
    ).toBe('第二个问题')
  })
})
