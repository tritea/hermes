// 共享全屏按钮用例：环境不支持整个不渲染（不摆点了没反应的控件）；支持
// 时 aria-pressed/文案随全屏状态切换、点击走 useFullscreen（→ utils 的
// toggleFullscreen）；fullscreenchange 到来原地翻转不重挂。另两条集成用
// 例钉侧栏两处头部的落位（第一层标题栏、第二层“⋯”菜单之前）。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ChatFullscreenButton from '@/components/ChatFullscreenButton.vue'
import ChatSidebar from '@/components/ChatSidebar.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { mountWithApp } from '@/test-utils/mount'
import type { AgentProxy, ResumablePage, ResumableSession, SessionSummary } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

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
})

describe('ChatFullscreenButton（共享按钮）', () => {
  it('不支持全屏的环境：按钮整个不渲染', () => {
    stubFullscreen({ supported: false })
    expect(mountButton().find('button').exists()).toBe(false)
  })

  it('支持时渲染：aria-pressed=false、文案“全屏”；点击请求全屏', async () => {
    const request = stubFullscreen({ supported: true })
    const wrapper = mountButton('chat-toggle-fullscreen')
    const button = wrapper.find('[data-testid="chat-toggle-fullscreen"]')
    expect(button.exists()).toBe(true)
    expect(button.attributes('aria-pressed')).toBe('false')
    expect(button.attributes('aria-label')).toBe('全屏')
    expect(button.attributes('title')).toBe('全屏')
    await button.trigger('click')
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('全屏中：aria-pressed=true、文案“退出全屏”、图标转 180°（读作“退出”）', () => {
    stubFullscreen({ supported: true, element: document.body })
    const wrapper = mountButton('chat-tree-fullscreen')
    const button = wrapper.find('[data-testid="chat-tree-fullscreen"]')
    expect(button.attributes('aria-pressed')).toBe('true')
    expect(button.attributes('aria-label')).toBe('退出全屏')
    expect(button.attributes('title')).toBe('退出全屏')
    const icon = button.find('i')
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

describe('侧栏两处头部的落位（第一层标题栏 / 第二层“⋯”之前）', () => {
  it('第二层头部有全屏按钮，排在助手名之后、“⋯”菜单之前', async () => {
    stubFullscreen({ supported: true })
    const wrapper = mountSidebar('ag-1')
    await flush()

    const header = wrapper.find('[data-testid="chat-agent-header"]')
    expect(header.exists()).toBe(true)
    const children = Array.from(header.element.children)
    const testIdOf = (el: Element): string => el.getAttribute('data-testid') ?? ''
    expect(children.length).toBeGreaterThanOrEqual(4)
    expect(testIdOf(children[0]!)).toBe('chat-agent-back')
    expect(testIdOf(children[1]!)).toBe('chat-agent-title')
    expect(testIdOf(children[2]!), '全屏钮在“⋯”菜单之前').toBe('chat-tree-fullscreen')
    expect(children[3]!.className).toContain('chat-sidebar__menu-wrap')
    // 既有契约不动：菜单本体仍在。
    expect(wrapper.find('[data-testid="chat-agent-menu"]').exists()).toBe(true)
  })

  it('第一层标题栏全屏按钮仍在，点击请求全屏（旧契约保持）', async () => {
    const request = stubFullscreen({ supported: true })
    const wrapper = mountSidebar('')
    await flush()

    const button = wrapper.find('[data-testid="chat-fullscreen"]')
    expect(button.exists()).toBe(true)
    expect(button.attributes('aria-pressed')).toBe('false')
    await button.trigger('click')
    expect(request).toHaveBeenCalledTimes(1)
  })
})
