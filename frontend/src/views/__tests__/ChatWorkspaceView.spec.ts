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
import { mountWithApp } from '@/test-utils/mount'
import { dispatchEvent } from '@/realtime/wiring'
import { ApiError } from '@/api/client'
import { StreamEventType } from '@/api/schema'
import type { AgentProxy, SessionDetail, SessionSummary, StreamEvent } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

vi.mock('@/api/endpoints', () => ({
  // 侧栏（票 45）的端点在视图级用例里也要 mock：分页页大小常量随模块一起给。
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

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

// stubWide 装 matchMedia 替身：jsdom 对媒体查询没有布局实现，宽窄由用例
// 决定（true=桌面双栏，false=窄屏单栏）。
function stubWide(matches: boolean): void {
  vi.stubGlobal(
    'matchMedia',
    vi.fn().mockImplementation(() => ({
      matches,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
    })),
  )
}

function sessionRow(overrides: Partial<SessionSummary> = {}): SessionSummary {
  return {
    id: 'sess-a',
    state: 'running',
    project_name: 'hermes',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    pending_requests: 0,
    source: 'agent',
    // 票 52：侧栏聊天页签按助手归属过滤；缺省对齐 proxyRow 的名字。
    token_name: '工作机',
    last_event_at: new Date(Date.now() - 3 * 60_000).toISOString(),
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

function detailRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    id: 'sess-a',
    state: 'running',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    // 缺省远程会话：对话面板按会话详情渲染，来源只影响 composer 形态
    // （票 15 起 hook 会话同布局，composer 换分叉卡）。
    source: 'agent',
    session_key: 'claude-key-a',
    queued_instructions: 0,
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

// proxyRow 造一行代理面板数据（票 15 的分叉目标候选，与 agentPanelModel
// 的 fixture 同形）。
function proxyRow(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return { agent_id: 'agent-1', name: '工作机', online: true, folders: ['C:/work'], running_sessions: 0, ...overrides }
}

// deltaEvent 造一条 agent.delta 流式片段（票 08 契约：载荷只有会话 ID、
// 流 ID、块序号与增量文本，不落库）。
function deltaEvent(claudeSessionID: string, seq: number): StreamEvent {
  return {
    seq,
    type: StreamEventType.AgentDelta,
    ref_id: claudeSessionID,
    payload: { claude_session_id: claudeSessionID, stream_id: 's1', block_index: 0, text: '流式片段' },
    created_at: '2026-01-02T00:10:00Z',
  }
}

// agentMessageEvent 造一条 agent.message 轻量信号（载荷只有会话 ID 与
// max_seq，正文按 seq 回拉）：轮次进展的服务端信号，工作台据此刷新详情。
function agentMessageEvent(claudeSessionID: string, seq: number): StreamEvent {
  return {
    seq,
    type: StreamEventType.AgentMessage,
    ref_id: claudeSessionID,
    payload: { claude_session_id: claudeSessionID, max_seq: 1 },
    created_at: '2026-01-02T00:10:00Z',
  }
}

// agentSessionEndedEvent 造一条 agent.session_ended（票 35）：代理断线时
// 服务端把该接入码名下未结束的行标 ended 后逐行发布，载荷只有行 ID（与
// session_rejected 同形、无 code——不是拒绝语义，不 toast）。
function agentSessionEndedEvent(rowID: string, seq: number): StreamEvent {
  return {
    seq,
    type: StreamEventType.AgentSessionEnded,
    ref_id: rowID,
    payload: { claude_session_id: rowID },
    created_at: '2026-01-02T00:15:00Z',
  }
}

function mountWorkspace(): VueWrapper {
  return mountWithApp(ChatWorkspaceView) as VueWrapper
}

// 每个用例结束卸载所有挂载：视图在 computed 里读共享的路由 ref，上一个
// 用例的实例不卸载的话会响应下个用例的 beforeEach，串出消息拉取。
enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  // 侧栏的小缓存是模块级共享状态：每条用例从干净缓存开始。
  resetChatSidebarCache()
  routeParams.value = { id: 'sess-a' }
  // 缺省落在侧栏第二层（已选中 agent-1），与既有“侧栏里有行”的用例对齐；
  // 助手列表层/抽屉的用例自行覆盖。
  routeQuery.value = { agent: 'agent-1' }
  listClaudeSessions.mockReset()
  getClaudeSession.mockReset()
  listSessionMessages.mockReset()
  sendSessionMessage.mockReset()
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
  listClaudeSessions.mockResolvedValue([sessionRow()])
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

  it('桌面双栏：聊天侧栏（标题、页签、树）与对话并排，当前会话高亮', async () => {
    stubWide(true)
    listClaudeSessions.mockResolvedValue([sessionRow({ id: 'sess-a' }), sessionRow({ id: 'sess-b', display_name: 'blog' })])
    const wrapper = mountWorkspace()
    await flush()

    // 侧栏是完整的一列：标题“对话”、两个页签、文件夹树（票 45）。
    const side = wrapper.find('[data-testid="chat-side"]')
    expect(side.exists()).toBe(true)
    expect(side.find('[data-testid="chat-sidebar-title"]').text()).toBe('对话')
    expect(side.find('[data-testid="chat-tab-chat"]').attributes('aria-selected')).toBe('true')
    expect(side.find('[data-testid="chat-tab-local"]').exists()).toBe(true)
    expect(side.find('[data-testid="chat-tree"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-open-sidebar"]').exists(), '宽屏不渲染列表按钮').toBe(false)

    // 无目录的已知行落在“未知目录”兜底节点里（默认展开），当前会话高亮。
    const current = wrapper.find('[data-testid="chat-row"][data-session-id="sess-a"]')
    expect(current.exists()).toBe(true)
    expect(current.attributes('data-active')).toBe('true')
    expect(wrapper.find('[data-testid="chat-row"][data-session-id="sess-b"]').attributes('data-active')).toBe('false')
    expect(current.find('[data-testid="chat-row-state"]').text()).toBe('正在工作')
  })

  it('桌面点侧栏已知行：直接进入 /chat/{id}（评审：已知行不再多一次面板），面板按新会话重挂', async () => {
    stubWide(true)
    listClaudeSessions.mockResolvedValue([sessionRow(), sessionRow({ id: 'sess-b', display_name: 'blog' })])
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
    expect(side.find('[data-testid="chat-tab-chat"]').exists()).toBe(true)
    expect(side.find('[data-testid="chat-tab-local"]').exists()).toBe(true)
    expect(side.find('[data-testid="chat-tree"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(false)
  })

  it('从对话返回列表（/chat/x → /chat）：侧栏完整，标题、页签、树都在', async () => {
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
    expect(side.find('[data-testid="chat-tab-chat"]').exists()).toBe(true)
    expect(side.find('[data-testid="chat-tab-local"]').exists()).toBe(true)
    expect(side.find('[data-testid="chat-tree"]').exists()).toBe(true)
    expect(side.find('[data-testid="chat-folder"]').exists()).toBe(true)
  })

  it('切换会话时流式气泡清空，不把上一会话的流带进新会话', async () => {
    stubWide(true)
    listClaudeSessions.mockResolvedValue([sessionRow(), sessionRow({ id: 'sess-b', display_name: 'blog' })])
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
    listClaudeSessions.mockResolvedValue([sessionRow(), sessionRow({ id: 'sess-b', display_name: 'blog' })])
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
    const sessionCalls = listClaudeSessions.mock.calls.length
    const agentCalls = listAgentProxies.mock.calls.length

    await wrapper.find('[data-testid="chat-open-sidebar"]').trigger('click') // 关
    await flush()
    await wrapper.find('[data-testid="chat-open-sidebar"]').trigger('click') // 再开
    await flush()

    expect(listClaudeSessions.mock.calls.length).toBe(sessionCalls)
    expect(listAgentProxies.mock.calls.length).toBe(agentCalls)
    expect(wrapper.find('[data-testid="chat-drawer"]').attributes('style') ?? '').not.toContain('display: none')
  })

  it('窄屏未选会话（/chat）：侧栏占满整幅（标题、页签、树），主区不渲染', async () => {
    stubWide(false)
    routeParams.value = {}
    const wrapper = mountWorkspace()
    await flush()

    const side = wrapper.find('[data-testid="chat-side"]')
    expect(side.exists()).toBe(true)
    expect(side.find('[data-testid="chat-sidebar-title"]').text()).toBe('对话')
    expect(side.find('[data-testid="chat-tab-chat"]').exists()).toBe(true)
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

  // —— ui 评审修复 4【中】：主区头部状态感知 ——

  it('主区头部：标题只留展示名，短编号降级成 meta 小字 + 运行中徽标（票 34）', async () => {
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
    expect(badge.text()).toBe('正在工作')
  })

  it('头部徽标随状态取词：空闲与已结束各自成词，未知状态不给徽标', async () => {
    stubWide(true)
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'idle' }))
    const idle = mountWorkspace()
    await flush()
    expect(idle.find('[data-testid="chat-main-state"]').text()).toBe('已完成')

    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'ended' }))
    const ended = mountWorkspace()
    await flush()
    expect(ended.find('[data-testid="chat-main-state"]').text()).toBe('已结束')

    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'weird' }))
    const unknown = mountWorkspace()
    await flush()
    expect(unknown.find('[data-testid="chat-main-state"]').exists()).toBe(false)
  })

  // 票 32 追加（用户实测痛点）：远程会话的“已结束”不再焊死 composer——
  // 本地助手重启后服务端把未完会话标 ended，但 message.send 会自动续开原
  // 对话；助手离线时给“上线后自动继续”的提示而不是禁输入。
  it('已结束的远程会话：composer 仍可用，助手离线给提示', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({ state: 'ended', source: 'agent' }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-agent-offline"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="chat-ended"]').exists()).toBe(false)
  })

  it('已结束的本机会话：composer 维持禁用（hooks 会话不自动续开）', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({ state: 'ended', source: 'hook' }))
    const wrapper = mountWorkspace()
    await flush()

    // hooks 会话的输入端被分叉卡替换（票 15）：缺省 composer 不在场，
    // “会话已结束”语境由分叉卡与说明行承载——面板的 ended 禁用逻辑不被
    // 远程化改动波及（remote prop 只对 agent 会话为真）。
    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(false)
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

  it('轮次信号触发详情静默刷新：空闲后徽标与 steering 收敛，面板不重挂', async () => {
    stubWide(true)
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'running' }))
    const wrapper = mountWorkspace()
    await flush()
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('正在工作')
    expect(wrapper.find('[data-testid="chat-steering"]').exists()).toBe(true)

    // 一轮结束：终稿落库（agent.message），此刻详情已是 idle。
    getClaudeSession.mockImplementation(async (id: string) => detailRow({ id, state: 'idle' }))
    dispatchEvent(agentMessageEvent('sess-a', 1))
    await flush()

    expect(getClaudeSession).toHaveBeenLastCalledWith('sess-a')
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('已完成')
    expect(wrapper.find('[data-testid="chat-steering"]').exists()).toBe(false)
    // 静默刷新不清快照：面板不闪 loading/错误态（不重挂）。
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(true)
    expect(wrapper.find('.van-loading').exists()).toBe(false)
    // 列表徽标同拍保真。
    expect(listClaudeSessions).toHaveBeenCalledTimes(2)
  })

  // 评审：/chat 没有打开的对话时 listVersion 从不 +1，侧栏徽标永远不更新。
// 列表态下任何 agent.message / 一轮结束提醒都应触发侧栏重拉第一页。
  it('列表态（/chat）下轮次信号也刷新侧栏：agent.message 与一轮结束提醒', async () => {
    stubWide(true)
    routeParams.value = {}
    const wrapper = mountWorkspace()
    await flush()
    expect(listClaudeSessions).toHaveBeenCalledTimes(1)

    dispatchEvent(agentMessageEvent('sess-a', 1))
    await flush()
    expect(listClaudeSessions, 'agent.message 让侧栏重拉第一页').toHaveBeenCalledTimes(2)

    dispatchEvent({
      seq: 5,
      type: StreamEventType.NoticeCreated,
      ref_id: 'notice-1',
      payload: { kind: 'turn_finished', session: { id: 'sess-a', display_name: 'hermes', short_key: 'c3d4', sub_agent: false, exists: true } },
      created_at: '2026-01-02T00:12:00Z',
    })
    await flush()
    expect(listClaudeSessions, '一轮结束提醒也算').toHaveBeenCalledTimes(3)
    expect(wrapper.find('[data-testid="chat-pick-empty"]').exists()).toBe(true)
  })

  it('其它会话的 agent.message 与无关事件不触发本工作台刷新', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()
    const detailCalls = getClaudeSession.mock.calls.length
    const listCalls = listClaudeSessions.mock.calls.length

    dispatchEvent(agentMessageEvent('other-sess', 2))
    dispatchEvent({ seq: 3, type: StreamEventType.AgentDelta, ref_id: 'sess-a', payload: { claude_session_id: 'sess-a', block_index: 0, text: 'x' }, created_at: '2026-01-02T00:10:00Z' })
    await flush()

    expect(getClaudeSession.mock.calls.length).toBe(detailCalls)
    expect(listClaudeSessions.mock.calls.length).toBe(listCalls)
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
    expect(wrapper.find('[data-testid="chat-main-state"]').text()).toBe('已完成')
    expect(wrapper.find('[data-testid="chat-steering"]').exists()).toBe(false)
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
    expect(listClaudeSessions).toHaveBeenCalledTimes(2)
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
    expect(listClaudeSessions).toHaveBeenCalledTimes(2)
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
    expect(replaceMock).toHaveBeenLastCalledWith('/chat/sess-forked')
    expect(pushMock).not.toHaveBeenCalled()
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
