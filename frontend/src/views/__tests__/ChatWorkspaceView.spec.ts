// 对话工作台用例（remote-agent 票 08，spec 3.5/4.4）：桌面（≥900px）双栏
// ——左栏会话列表（展示名、短标识、状态、相对时间、远程 chip、当前项高
// 亮）随点随切、右侧对话主区（SessionChatPanel 全高形态）；窄屏单栏两态
// （列表 ↔ 对话，返回回列表）；列表顶部“新建远程会话”入口跳回会话页签；
// 非远程会话给提示不渲染对话面板；切换会话面板重挂、流式气泡不串场。
// 端点全部 mock；宽窄断点用可换的 matchMedia 替身驱动。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ChatWorkspaceView from '@/views/ChatWorkspaceView.vue'
import { mountWithApp } from '@/test-utils/mount'
import { dispatchEvent } from '@/realtime/wiring'
import { ApiError } from '@/api/client'
import { StreamEventType } from '@/api/schema'
import type { SessionDetail, SessionSummary, StreamEvent } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

vi.mock('@/api/endpoints', () => ({
  listClaudeSessions: vi.fn(),
  getClaudeSession: vi.fn(),
  listSessionMessages: vi.fn(),
  sendSessionMessage: vi.fn(),
}))

const listClaudeSessions = vi.mocked(endpoints.listClaudeSessions)
const getClaudeSession = vi.mocked(endpoints.getClaudeSession)
const listSessionMessages = vi.mocked(endpoints.listSessionMessages)
const sendSessionMessage = vi.mocked(endpoints.sendSessionMessage)

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))

// routeParams 用 Vue ref 做可换壳：视图在 computed 里读 route.params.id
//（依赖收集），用例换成新值即模拟“导航完成”，组件随之响应。
const routeParams = ref<Record<string, unknown>>({ id: 'sess-a' })

// vue-router：工作台按路由参数取会话 ID，切换与返回都走 push。params 走
// getter：每次读取都落到 ref 当前值，视图 computed 的依赖收集才成立。
vi.mock('vue-router', () => ({
  useRoute: () => ({
    get params() {
      return routeParams.value
    },
    query: {},
  }),
  useRouter: () => ({ push: pushMock, replace: vi.fn() }),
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
    // 缺省远程会话：工作台的对话面板只对 source=agent 渲染。
    source: 'agent',
    queued_instructions: 0,
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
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

function rowOf(wrapper: VueWrapper, sessionID: string): ReturnType<VueWrapper['find']> {
  return wrapper.find(`[data-testid="chat-session-item"][data-session-id="${sessionID}"]`)
}

function mountWorkspace(): VueWrapper {
  return mountWithApp(ChatWorkspaceView) as VueWrapper
}

// 每个用例结束卸载所有挂载：视图在 computed 里读共享的路由 ref，上一个
// 用例的实例不卸载的话会响应下个用例的 beforeEach，串出消息拉取。
enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  routeParams.value = { id: 'sess-a' }
  listClaudeSessions.mockReset()
  getClaudeSession.mockReset()
  listSessionMessages.mockReset()
  sendSessionMessage.mockReset()
  pushMock.mockReset()
  listClaudeSessions.mockResolvedValue([sessionRow()])
  getClaudeSession.mockImplementation(async (id: string) => detailRow({ id }))
  listSessionMessages.mockResolvedValue({ messages: [], has_more: false })
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('ChatWorkspaceView 会话工作台（票 08）', () => {
  it('桌面双栏：列表与对话并排，行内要素齐全，当前会话高亮', async () => {
    stubWide(true)
    listClaudeSessions.mockResolvedValue([
      sessionRow(),
      sessionRow({ id: 'sess-b', display_name: 'blog', short_key: 'e5f6', state: 'idle', source: 'agent' }),
      sessionRow({ id: 'sess-c', display_name: '本地会话', short_key: 'a1b2', state: 'ended', source: 'hook' }),
    ])
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-side"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(true)

    const rows = wrapper.findAll('[data-testid="chat-session-item"]')
    expect(rows).toHaveLength(3)
    // 桌面端有全局侧栏，列表头不再放返回箭头。
    expect(wrapper.find('[data-testid="chat-side-back"]').exists()).toBe(false)
    const current = rowOf(wrapper, 'sess-a')
    expect(current.classes()).toContain('chat-session-list__row--active')
    expect(current.attributes('data-active')).toBe('true')
    expect(rowOf(wrapper, 'sess-b').attributes('data-active')).toBe('false')
    // 行内要素：短标识、状态徽标、相对时间与远程 chip（hook 行不标远程）。
    expect(current.find('[data-testid="chat-session-key"]').text()).toBe('c3d4')
    expect(current.find('[data-testid="chat-session-state"]').text()).toBe('进行中')
    expect(current.find('[data-testid="chat-session-time"]').text()).toContain('分钟前')
    expect(current.find('[data-testid="chat-session-remote"]').text()).toBe('远程')
    expect(rowOf(wrapper, 'sess-b').find('[data-testid="chat-session-state"]').text()).toBe('空闲')
    expect(rowOf(wrapper, 'sess-c').find('[data-testid="chat-session-remote"]').exists()).toBe(false)
  })

  it('桌面点其它行：路由切到 /chat/{id}，面板按新会话重挂（不整页刷新）', async () => {
    stubWide(true)
    listClaudeSessions.mockResolvedValue([sessionRow(), sessionRow({ id: 'sess-b', display_name: 'blog' })])
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(true)
    expect(listSessionMessages).toHaveBeenCalledWith('sess-a', 0, 100)

    await rowOf(wrapper, 'sess-b').trigger('click')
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

  it('窄屏选中会话：只显示对话态，返回按钮回列表', async () => {
    stubWide(false)
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-side"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(true)

    await wrapper.find('[data-testid="header-back"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/chat')
  })

  it('窄屏未选会话（/chat）：只显示列表态，返回按钮回会话页签', async () => {
    stubWide(false)
    routeParams.value = {}
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-side"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="chat-session-item"]')).toHaveLength(1)
    // 窄屏没有全局导航（标签栏/侧栏都不在 /chat 上）：列表态给返回入口。
    await wrapper.find('[data-testid="chat-side-back"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/sessions')
  })

  it('桌面未选会话（/chat）：双栏都在，主区给选择提示', async () => {
    stubWide(true)
    routeParams.value = {}
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-side"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-main"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-pick-empty"]').text()).toContain('选择一个会话')
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(false)
  })

  it('非远程会话：主区提示不渲染对话面板，也不拉消息流', async () => {
    stubWide(true)
    getClaudeSession.mockResolvedValue(detailRow({ source: 'hook' }))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-non-remote"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(false)
    expect(listSessionMessages).not.toHaveBeenCalled()
  })

  it('列表顶部“新建远程会话”入口跳回会话页签（完整代理面板所在）', async () => {
    stubWide(true)
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-new-session"]').text()).toBe('新建远程会话')
    await wrapper.find('[data-testid="chat-new-session"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/sessions')
  })

  it('列表加载失败：可重试错误态，重试成功后渲染行', async () => {
    stubWide(true)
    listClaudeSessions.mockRejectedValueOnce(new Error('network down'))
    const wrapper = mountWorkspace()
    await flush()

    expect(wrapper.find('[data-testid="chat-list-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-session-item"]').exists()).toBe(false)

    await wrapper.find('[data-testid="chat-list-retry"]').trigger('click')
    await flush()

    expect(wrapper.find('[data-testid="chat-list-error"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="chat-session-item"]')).toHaveLength(1)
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
