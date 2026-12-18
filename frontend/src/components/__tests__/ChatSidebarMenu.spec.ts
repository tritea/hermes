// 侧栏“⋯”菜单 / 刷新 / 助手行计数用例（票 55 独立审查的回归；从
// ChatSidebar.spec 拆出——覆盖不变，挂载方式与造数同一套替身）：
// 离线助手没有菜单；菜单带 aria 状态、点外面或 Esc 收起；手动刷新保留
// 展开状态并逐目录重取第一页；“进行中”计数把 waiting 一并算入。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ChatSidebar from '@/components/ChatSidebar.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { mountWithApp } from '@/test-utils/mount'
import { ApiError } from '@/api/client'
import type { AgentProxy, ResumablePage, ResumableSession, SessionSummary } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

const showToastMock = vi.hoisted(() => vi.fn())
const showConfirmDialogMock = vi.hoisted(() => vi.fn())

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock, showConfirmDialog: showConfirmDialogMock }
})

vi.mock('@/api/endpoints', () => ({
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

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: pushMock }) }))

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
  return { agent_id: 'ag-1', name: '工作机', online: true, folders: ['/x/hermes', '/y/blog'], running_sessions: 0, ...overrides }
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

function mountSidebar(currentId = '', agentID = 'ag-1'): VueWrapper {
  return mountWithApp(ChatSidebar, { props: { currentId, agentID } }) as VueWrapper
}

function folderOf(wrapper: VueWrapper, path: string): ReturnType<VueWrapper['find']> {
  return wrapper.find(`[data-testid="chat-folder"][data-folder="${path}"]`)
}

async function expandFolder(wrapper: VueWrapper, path: string): Promise<void> {
  await folderOf(wrapper, path).find('[data-testid="chat-folder-head"]').trigger('click')
  await flush()
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  resetChatSidebarCache()
  pushMock.mockReset()
  showToastMock.mockReset()
  showConfirmDialogMock.mockReset()
  showConfirmDialogMock.mockResolvedValue('confirm')
  for (const fn of [listAgentProxies, listClaudeSessions, listAgentFolders, listResumableSessions]) {
    fn.mockReset()
  }
  listAgentProxies.mockResolvedValue([proxyRow()])
  listClaudeSessions.mockResolvedValue([sessionRow()])
  listAgentFolders.mockResolvedValue([])
  listResumableSessions.mockResolvedValue(pageOf([]))
})

describe('“⋯”菜单 / 刷新 / 助手行计数（票 55 审查）', () => {
  it('助手离线：第二层给提示行，“⋯”菜单整个不出现（票 55 审查 ⑪）', async () => {
    listAgentProxies.mockResolvedValue([proxyRow({ online: false })])
    const wrapper = mountSidebar('', 'ag-1')
    await flush()
    expect(wrapper.find('[data-testid="chat-agent-offline"]').exists()).toBe(true)
    // 离线时“停止全部”没有意义：菜单按钮不渲染，也就没有空菜单可点开。
    expect(wrapper.find('[data-testid="chat-agent-menu"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists(), '离线不提供停止全部').toBe(false)
  })

  // 票 55 审查 ⑪：“⋯”菜单可访问性——aria 属性、点外面与 Esc 都能收起。
  it('“⋯”菜单带 aria 状态，点外面或按 Esc 收起', async () => {
    const wrapper = mountSidebar()
    await flush()
    const button = wrapper.find('[data-testid="chat-agent-menu"]')
    expect(button.attributes('aria-haspopup')).toBe('menu')
    expect(button.attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(false)

    await button.trigger('click')
    expect(button.attributes('aria-expanded')).toBe('true')
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(true)

    // 菜单内部的点击不收起（先点开菜单本身再一次：按钮在 wrap 内）。
    await button.trigger('click') // 收起
    await button.trigger('click') // 再开
    document.body.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }))
    await flush()
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists(), '点外面收起').toBe(false)

    await button.trigger('click')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flush()
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists(), 'Esc 收起').toBe(false)
  })

  // 票 55 审查 ②：手动刷新保留展开状态（不再把展开的目录折起来），并且
  // 对每个已展开目录重新请求第一页。
  it('刷新：展开的目录保持展开且各自重新请求第一页', async () => {
    listAgentFolders.mockResolvedValue([
      { folder: '/x/hermes', count: 1 },
      { folder: '/y/blog', count: 1 },
    ])
    listResumableSessions.mockResolvedValue(pageOf([]))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    await expandFolder(wrapper, '/y/blog')
    expect(listResumableSessions).toHaveBeenCalledTimes(2)

    await wrapper.find('[data-testid="chat-refresh"]').trigger('click')
    await flush(8)

    expect(folderOf(wrapper, '/x/hermes').attributes('data-expanded')).toBe('true')
    expect(folderOf(wrapper, '/y/blog').attributes('data-expanded')).toBe('true')
    // 两个目录各自重新请求第一页（offset=0）。
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/x/hermes', { offset: 0, limit: 50, subtree: false })
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/y/blog', { offset: 0, limit: 50, subtree: false })
    expect(listResumableSessions.mock.calls.filter((call) => call[2]?.offset === 0)).toHaveLength(4)
  })

  // 票 55 审查 ④：助手行的“进行中”计数把 waiting 一并算进去（与快照取大）。
  it('助手行进行中计数：waiting 也计入（与快照取大）', async () => {
    listAgentProxies.mockResolvedValue([proxyRow({ agent_id: 'ag-1', name: '工作机', running_sessions: 0 })])
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'w1', state: 'waiting', display_name: '等你确认', token_name: '工作机' }),
      sessionRow({ id: 'i1', state: 'idle', display_name: '空闲', token_name: '工作机' }),
    ])
    const wrapper = mountSidebar('', '')
    await flush()
    const meta = wrapper.find('[data-testid="chat-agent-count"]').text()
    expect(meta).toContain('1 个进行中')
    expect(meta).toContain('2 个对话')
  })

})

// 契约（本文件）：chat-agent-menu（aria-haspopup/expanded，离线不渲染）、
// chat-stop-all（菜单项）、chat-refresh（保留展开并逐目录重取第一页）、
// chat-agent-count（“进行中”计入 waiting，与快照取大）。
