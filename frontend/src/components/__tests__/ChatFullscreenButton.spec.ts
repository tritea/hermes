// 共享全屏按钮用例（票 61 起不再按环境隐藏：不支持时照样渲染，点击给一
// 句白话说明；Vant 4.10.2 的图标字体里没有 fullscreen 字形，van-icon 渲
// 染成透明空白——所以用例必须断言 SVG 真的渲染出来，不能只看 testid）。
// 支持时 aria-pressed/文案随全屏状态切换、点击走 useFullscreen（→ utils
// 的 toggleFullscreen）；fullscreenchange 到来原地翻转不重挂。另两条集成
// 用例钉侧栏的落位：只有第一层标题栏那一颗，第二层头部不再放（票 61 审
// 查：窄屏与 /chat?agent= 下两层头部上下叠着，两颗会撞车）。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ChatFullscreenButton from '@/components/ChatFullscreenButton.vue'
import ChatSidebar from '@/components/ChatSidebar.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { mountWithApp } from '@/test-utils/mount'
import type { AgentProxy, ResumablePage, ResumableSession, SessionSummary } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

const showToastMock = vi.hoisted(() => vi.fn())

// vant 只替身 showToast（jsdom 里 toast 异步挂载，节点断言不稳）：不支持
// 环境的点击说明断言落在调用上，组件其余 UI 照常装配。
vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock }
})

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: pushMock }) }))

vi.mock('@/api/endpoints', () => ({
  // 分页页大小是端点模块的常量：mock 全模块时必须一起给（组件 import 它）。
  AGENT_PAGE_LIMIT: 50,
  listAgentProxies: vi.fn(),
  listClaudeSessions: vi.fn(),
  listAgentFolders: vi.fn(),
  listResumableSessions: vi.fn(),
  listAgentDirs: vi.fn(),
  createAgentSession: vi.fn(),
  resumeAgentSession: vi.fn(),
  interruptSession: vi.fn(),
  stopAllAgentSessions: vi.fn(),
}))

const listAgentProxies = vi.mocked(endpoints.listAgentProxies)
const listClaudeSessions = vi.mocked(endpoints.listClaudeSessions)
const listAgentFolders = vi.mocked(endpoints.listAgentFolders)
const listResumableSessions = vi.mocked(endpoints.listResumableSessions)

async function flush(times = 5): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function proxyRow(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return { agent_id: 'ag-1', name: '工作机', online: true, folders: ['/x/hermes'], running_sessions: 0, ...overrides }
}

function sessionRow(overrides: Partial<SessionSummary> = {}): SessionSummary {
  const base: SessionSummary = {
    id: 'sess-a',
    state: 'idle',
    project_name: 'hermes',
    cwd: '/x/hermes',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    pending_requests: 0,
    last_event_at: new Date(Date.now() - 3 * 60_000).toISOString(),
    created_at: '2026-01-01T00:00:00Z',
    source: 'agent',
    session_key: 'key-a',
    token_name: '工作机',
    ...overrides,
  }
  return { ...base, title: base.title ?? (overrides.display_name ?? 'hermes') }
}

function pageOf(items: ResumableSession[], total = items.length, offset = 0): ResumablePage {
  return { items, total, offset, limit: 50 }
}

// stubFullscreen 摆全屏能力与状态（jsdom 原生都缺）；request 供点击断言。
function stubFullscreen(options: { supported?: boolean; element?: unknown } = {}): Fn {
  const request = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(document.documentElement, 'requestFullscreen', { value: options.supported === false ? undefined : request, configurable: true })
  Object.defineProperty(document, 'exitFullscreen', { value: vi.fn().mockResolvedValue(undefined), configurable: true })
  Object.defineProperty(document, 'fullscreenEnabled', { value: options.supported === true, configurable: true })
  Object.defineProperty(document, 'fullscreenElement', { value: options.element ?? null, configurable: true })
  return request
}

type Fn = ReturnType<typeof vi.fn>

function mountButton(testid = 'chat-fullscreen'): VueWrapper {
  return mountWithApp(ChatFullscreenButton, { props: { testid } }) as VueWrapper
}

// mountSidebar 挂侧栏：agentID='' 落第一层（助手列表），'ag-1' 落第二层。
function mountSidebar(agentID: string): VueWrapper {
  return mountWithApp(ChatSidebar, { props: { currentId: '', agentID } }) as VueWrapper
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  resetChatSidebarCache()
  pushMock.mockReset()
  showToastMock.mockReset()
  listAgentProxies.mockReset()
  listClaudeSessions.mockReset()
  listAgentFolders.mockReset()
  listResumableSessions.mockReset()
  listAgentProxies.mockResolvedValue([proxyRow()])
  listClaudeSessions.mockResolvedValue([sessionRow()])
  listAgentFolders.mockResolvedValue([])
  listResumableSessions.mockResolvedValue(pageOf([]))
})

afterEach(() => {
  delete (document as unknown as Record<string, unknown>).fullscreenEnabled
  delete (document as unknown as Record<string, unknown>).fullscreenElement
  delete (document.documentElement as unknown as Record<string, unknown>).requestFullscreen
})

describe('ChatFullscreenButton（共享按钮；票 61 起不随环境隐藏）', () => {
  it('不支持全屏的环境：按钮仍渲染且图标是内联 SVG；点击给白话说明，不请求全屏', async () => {
    const request = stubFullscreen({ supported: false })
    const wrapper = mountButton('chat-fullscreen')
    const button = wrapper.find('[data-testid="chat-fullscreen"]')
    expect(button.exists(), '按钮照常渲染（不再 v-if 隐藏）').toBe(true)
    // 关键契约：图标真的画出来（SVG 节点在场），不是透明空白。
    expect(button.element.querySelector('svg')).not.toBeNull()
    expect(button.attributes('aria-pressed')).toBe('false')
    await button.trigger('click')
    expect(showToastMock, '点击给一句白话说明，不静默').toHaveBeenCalledTimes(1)
    expect(showToastMock).toHaveBeenCalledWith('这个浏览器不支持全屏：换 Chrome 打开，或添加到主屏幕使用。')
    expect(request, '不支持时不产生全屏请求').not.toHaveBeenCalled()
  })

  it('支持时渲染：SVG 在场，aria-pressed=false、文案“全屏”；点击请求全屏', async () => {
    const request = stubFullscreen({ supported: true })
    const wrapper = mountButton('chat-toggle-fullscreen')
    const button = wrapper.find('[data-testid="chat-toggle-fullscreen"]')
    expect(button.exists()).toBe(true)
    expect(button.element.querySelector('svg'), '图标真的画出来').not.toBeNull()
    expect(button.attributes('aria-pressed')).toBe('false')
    expect(button.attributes('aria-label')).toBe('全屏')
    expect(button.attributes('title')).toBe('全屏')
    await button.trigger('click')
    expect(request).toHaveBeenCalledTimes(1)
    expect(showToastMock, '支持时不弹说明').not.toHaveBeenCalled()
  })

  it('全屏中：aria-pressed=true、文案“退出全屏”、图标换“收拢”字形', () => {
    stubFullscreen({ supported: true, element: document.body })
    const wrapper = mountButton('chat-tree-fullscreen')
    const button = wrapper.find('[data-testid="chat-tree-fullscreen"]')
    expect(button.attributes('aria-pressed')).toBe('true')
    expect(button.attributes('aria-label')).toBe('退出全屏')
    expect(button.attributes('title')).toBe('退出全屏')
    const icon = button.find('svg')
    expect(icon.exists()).toBe(true)
    expect(icon.classes()).toContain('chat-fullscreen__icon--exit')
  })

  it('fullscreenchange 到来：aria 状态原地翻转（按钮不重挂）', async () => {
    stubFullscreen({ supported: true })
    const wrapper = mountButton()
    expect(wrapper.find('button').attributes('aria-pressed')).toBe('false')

    Object.defineProperty(document, 'fullscreenElement', { value: document.body, configurable: true })
    document.dispatchEvent(new Event('fullscreenchange'))
    await wrapper.vm.$nextTick()
    expect(wrapper.find('button').attributes('aria-pressed')).toBe('true')
    expect(wrapper.find('button').attributes('aria-label')).toBe('退出全屏')

    Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
    document.dispatchEvent(new Event('fullscreenchange'))
    await wrapper.vm.$nextTick()
    expect(wrapper.find('button').attributes('aria-pressed')).toBe('false')
    expect(wrapper.find('button').attributes('aria-label')).toBe('全屏')
  })
})

describe('侧栏全屏钮的落位（只有第一层标题栏那一颗）', () => {
  it('第二层头部不再放全屏按钮（票 61 审查：两层头部同屏不撞车）', async () => {
    stubFullscreen({ supported: true })
    const wrapper = mountSidebar('ag-1')
    await flush()

    const header = wrapper.find('[data-testid="chat-agent-header"]')
    expect(header.exists()).toBe(true)
    const children = Array.from(header.element.children)
    const testIdOf = (el: Element): string => el.getAttribute('data-testid') ?? ''
    expect(testIdOf(children[0]!)).toBe('chat-agent-back')
    expect(testIdOf(children[1]!)).toBe('chat-agent-title')
    expect(children[2]!.className).toContain('chat-sidebar__menu-wrap')
    expect(header.find('[data-testid="chat-tree-fullscreen"]').exists(), '第二层头部没有全屏钮').toBe(false)
    // 标题栏那颗仍在：进入助手后同屏恰好一颗。
    expect(wrapper.findAll('button.chat-fullscreen')).toHaveLength(1)
    expect(wrapper.find('[data-testid="chat-fullscreen"]').exists()).toBe(true)
    // 既有契约不动：菜单本体仍在。
    expect(wrapper.find('[data-testid="chat-agent-menu"]').exists()).toBe(true)
  })

  it('第一层标题栏全屏按钮仍在，图标是 SVG，点击请求全屏（旧契约保持）', async () => {
    const request = stubFullscreen({ supported: true })
    const wrapper = mountSidebar('')
    await flush()

    const button = wrapper.find('[data-testid="chat-fullscreen"]')
    expect(button.exists()).toBe(true)
    expect(button.element.querySelector('svg'), '图标真的画出来').not.toBeNull()
    expect(button.attributes('aria-pressed')).toBe('false')
    await button.trigger('click')
    expect(request).toHaveBeenCalledTimes(1)
  })
})
