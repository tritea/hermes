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
import { dispatchEvent } from '@/realtime/wiring'
import { ApiError } from '@/api/client'
import { StreamEventType } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import {
  agentMessageEvent,
  deltaEvent,
  detailRow,
  flush,
  mountWorkspace,
  proxyRow,
  sessionRow,
  stubWide,
} from '@/test-utils/chatWorkspaceHarness'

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

// sidebarListCalls 只数侧栏自己的列表拉取（不带 state 的调用）：票 60 起
// 置顶组按 state 各取一次打开着的对话，不该混进侧栏刷新的计数。
function sidebarListCalls(): number {
  return listClaudeSessions.mock.calls.filter((call) => call[0]?.state === undefined).length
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
    // 票 55：行内不再有状态词——运行中用跳动圆点表达。
    expect(current.attributes('data-running')).toBe('true')
    expect(current.find('[data-testid="chat-row-dot"]').exists()).toBe(true)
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

  it('桌面双栏：页头不带全屏钮，侧栏可见的全屏按钮恰好一个（票 61 审查回带）', async () => {
    stubWide(true)
    Object.defineProperty(document, 'fullscreenEnabled', { value: true, configurable: true })
    Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
    Object.defineProperty(document.documentElement, 'requestFullscreen', { value: vi.fn().mockResolvedValue(undefined), configurable: true })
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="app-fullscreen"]').exists()).toBe(false)
    // 桌面选中助手：侧栏两层头部都在 DOM，第一层标题栏与第二层各有一颗
    // 全屏钮——第二层那颗标了窄屏专用类（chat-sidebar__fs-narrow），≥900px
    // 由 CSS 隐藏（jsdom 不算布局，类在不在场是这里能钉的全部；规则本身
    // 由 chat55 样式契约读源钉住）。可见的恰好一颗，testid 是第一层的
    // chat-fullscreen。
    const buttons = wrapper.findAll('button.chat-fullscreen')
    expect(buttons).toHaveLength(2)
    const visible = buttons.filter((button) => !button.classes().includes('chat-sidebar__fs-narrow'))
    expect(visible, '桌面可见的全屏按钮恰好一个').toHaveLength(1)
    expect(visible[0]!.attributes('data-testid')).toBe('chat-fullscreen')
  })
})
