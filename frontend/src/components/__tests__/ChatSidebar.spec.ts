// 聊天式侧栏用例（票 45，spec 决策 51；票 68 统一成一种对话）：无页签、
// 按助手取统一对话列表、目录成树与懒加载（折叠不发请求、展开取第一页并
// 与电脑扫描合并、滚动到底取下一页并在 total 处停）、一行一对话（按
// conversation_id 合并，扫描条目按会话键去重）、状态词渲染、点击行为（已知
// 对话直接进入；只在电脑上的条目建只读跟随行再进入）、行级停止失败 toast
// 服务端文案、全屏按钮、新对话入口与助手引导。端点在测试里全部 mock。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ChatSidebar from '@/components/ChatSidebar.vue'
import ChatAgentList from '@/components/ChatAgentList.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { resetOpenGroupCache } from '@/components/useChatOpenGroup'
import { mountWithApp } from '@/test-utils/mount'
import { ApiError } from '@/api/client'
import type { Conversation, ConversationPage } from '@/api/conversationSchema'
import type { AgentFolder, AgentProxy, ResumablePage, ResumableSession } from '@/api/schema'
import * as agentConversations from '@/api/agentConversations'
import * as agentFollow from '@/api/agentFollow'
import * as endpoints from '@/api/endpoints'

const showToastMock = vi.hoisted(() => vi.fn())
const showConfirmDialogMock = vi.hoisted(() => vi.fn())

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock, showConfirmDialog: showConfirmDialogMock }
})

vi.mock('@/api/agentConversations', () => ({ listConversations: vi.fn() }))
vi.mock('@/api/agentFollow', () => ({ followLocalSession: vi.fn() }))

vi.mock('@/api/endpoints', () => ({
  AGENT_PAGE_LIMIT: 50,
  listAgentProxies: vi.fn(),
  listAgentFolders: vi.fn(),
  listResumableSessions: vi.fn(),
  listAgentDirs: vi.fn(),
  createAgentSession: vi.fn(),
  resumeAgentSession: vi.fn(),
  interruptSession: vi.fn(),
  stopAllAgentSessions: vi.fn(),
  stopSession: vi.fn(),
}))

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: pushMock }) }))

const listConversations = vi.mocked(agentConversations.listConversations)
const followLocalSession = vi.mocked(agentFollow.followLocalSession)
const listAgentProxies = vi.mocked(endpoints.listAgentProxies)
const listAgentFolders = vi.mocked(endpoints.listAgentFolders)
const listResumableSessions = vi.mocked(endpoints.listResumableSessions)
const listAgentDirs = vi.mocked(endpoints.listAgentDirs)
const createAgentSession = vi.mocked(endpoints.createAgentSession)
const interruptSession = vi.mocked(endpoints.interruptSession)
const stopAllAgentSessions = vi.mocked(endpoints.stopAllAgentSessions)

async function flush(times = 5): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function proxyRow(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return { agent_id: 'ag-1', name: '工作机', online: true, folders: ['/x/hermes', '/y/blog'], running_sessions: 0, ...overrides }
}

function conversationRow(overrides: Partial<Conversation> = {}): Conversation {
  return {
    id: 'conv-a',
    session_key: 'key-a',
    cwd: '/x/hermes',
    project_name: 'hermes',
    title: 'hermes',
    display_name: 'hermes',
    last_prompt: '',
    short_key: 'c3d4',
    sub_agent: false,
    web_session_id: 'web-a',
    local_session_id: null,
    view_only: false,
    state: 'idle',
    pending_requests: 0,
    driver: { state: 'none', agent_online: true, updated_at: new Date(Date.now() - 3 * 60_000).toISOString() },
    created_at: '2026-01-01T00:00:00Z',
    agent_id: 'ag-1',
    row_ids: ['web-a'],
    ...overrides,
  }
}

function conversationPage(items: Conversation[], total = items.length, page = 1, limit = 50): ConversationPage {
  return { items, total, page, limit }
}

function resumableRow(overrides: Partial<ResumableSession> = {}): ResumableSession {
  return {
    session_id: 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d',
    display_name: '',
    summary: '电脑上的旧对话',
    created_at: new Date(Date.now() - 5 * 60_000).toISOString(),
    interactive: false,
    folder: '/x/hermes',
    conversation_id: null,
    ...overrides,
  }
}

function pageOf(
  items: ResumableSession[],
  total = items.length,
  offset = 0,
  extra: Partial<ResumablePage> = {},
): ResumablePage {
  return { items, total, offset, limit: 50, ...extra }
}

// stubConversations 把 mock 的 listConversations 接成按目录过滤；open 是
// {open:1} 查询（置顶组）看到的数据。
function stubConversations(items: Conversation[], open: Conversation[] = []): void {
  listConversations.mockImplementation(async (query) => {
    if (query.open === true || query.open === 1) return conversationPage(open)
    const folder = query.folder ?? ''
    if (folder !== '') return conversationPage(items.filter((item) => item.cwd === folder))
    return conversationPage(items)
  })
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

function rowOf(wrapper: VueWrapper, marker: string): ReturnType<VueWrapper['find']> {
  const rows = wrapper.findAll('[data-testid="chat-row"]')
  const row = rows.find((node) => node.text().includes(marker))
  expect(row, `找不到含 ${marker} 的行（${rows.length} 行）`).toBeDefined()
  return row!
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  resetChatSidebarCache()
  resetOpenGroupCache()
  pushMock.mockReset()
  showToastMock.mockReset()
  showConfirmDialogMock.mockReset()
  showConfirmDialogMock.mockResolvedValue('confirm')
  for (const fn of [
    listConversations,
    followLocalSession,
    listAgentProxies,
    listAgentFolders,
    listResumableSessions,
    listAgentDirs,
    createAgentSession,
    interruptSession,
    stopAllAgentSessions,
  ]) {
    fn.mockReset()
  }
  const stopSession = vi.mocked(endpoints.stopSession)
  stopSession.mockReset()

  listAgentProxies.mockResolvedValue([proxyRow()])
  stubConversations([conversationRow()])
  listAgentFolders.mockResolvedValue([])
  listResumableSessions.mockResolvedValue(pageOf([]))
  listAgentDirs.mockResolvedValue({ items: [], total: 0, offset: 0, limit: 50 })
  createAgentSession.mockResolvedValue({ claude_session_id: 'cs-new' })
  interruptSession.mockResolvedValue(undefined)
  stopAllAgentSessions.mockResolvedValue({ stopped: 1 })
  followLocalSession.mockResolvedValue({ follow_session_id: 'follow-row-1', online: true })
})

afterEach(() => {
  vi.unstubAllGlobals()
  delete (document as unknown as Record<string, unknown>).fullscreenEnabled
})

describe('统一对话列表与树（票 68）', () => {
  it('没有页签；目录 = 对话的目录 ∪ 文件夹索引，按路径排序；徽标以展开后的服务端总数为准', async () => {
    stubConversations([
      conversationRow({ id: 's1', cwd: '/x/hermes' }),
      conversationRow({ id: 's2', cwd: '/x/blog', title: '博客对话' }),
      conversationRow({ id: 's3', cwd: '/home/me', title: '家里的对话' }),
    ])
    listAgentFolders.mockResolvedValue([
      { folder: '/x/hermes', count: 4 },
      { folder: '/y/only', count: 2 },
    ] satisfies AgentFolder[])
    listResumableSessions.mockResolvedValue(pageOf([], 4))
    const wrapper = mountSidebar()
    await flush()

    expect(wrapper.find('[data-testid="chat-tab-chat"]').exists(), '页签取消').toBe(false)
    expect(wrapper.find('[data-testid="chat-tab-local"]').exists(), '页签取消').toBe(false)
    const folders = wrapper.findAll('[data-testid="chat-folder"]').map((node) => node.attributes('data-folder'))
    expect(folders).toEqual(['/home/me', '/x/blog', '/x/hermes', '/y/only'])
    expect(folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-count"]').exists()).toBe(false)
    expect(folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-label"]').attributes('title')).toBe('/x/hermes')

    await expandFolder(wrapper, '/x/hermes')
    expect(folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-count"]').text(), '展开后取扫描页 total').toBe('4')
    expect(listConversations).toHaveBeenCalledWith({ agent_id: 'ag-1', folder: '/x/hermes', subtree: 0, limit: 100 })
  })

  it('文件夹默认折叠不发请求；展开取该目录对话与扫描页；电脑条目按扫描条目成行', async () => {
    listAgentFolders.mockResolvedValue([{ folder: '/x/hermes', count: 1 }])
    stubConversations([])
    listResumableSessions.mockResolvedValue(pageOf([resumableRow({ session_id: 'uuid-1', summary: '电脑上的旧对话' })]))
    const wrapper = mountSidebar()
    await flush()
    expect(listAgentFolders).toHaveBeenCalled()
    expect(listResumableSessions, '折叠时一个请求都不发').not.toHaveBeenCalled()

    await expandFolder(wrapper, '/x/hermes')
    expect(folderOf(wrapper, '/x/hermes').attributes('data-expanded')).toBe('true')
    expect(listConversations).toHaveBeenCalledWith({ agent_id: 'ag-1', folder: '/x/hermes', subtree: 0, limit: 100 })
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/x/hermes', { offset: 0, limit: 50, subtree: false })
    expect(folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-rows"]').exists()).toBe(true)
    const row = rowOf(wrapper, '电脑上的旧对话')
    expect(row.attributes('data-kind')).toBe('computer')
    expect(row.find('[data-testid="chat-row-computer"]').text()).toBe('只在电脑上')
    expect(row.find('[data-testid="chat-row-state"]').text()).toBe('没在跑')
  })

  it('滚动到底取下一页，offset + 返回条数 >= total 后停止', async () => {
    listAgentFolders.mockResolvedValue([{ folder: '/x/hermes', count: 61 }])
    stubConversations([])
    const first = Array.from({ length: 50 }, (_, i) => resumableRow({ session_id: `uuid-${i}`, summary: `旧对话 ${i}` }))
    listResumableSessions
      .mockResolvedValueOnce(pageOf(first, 61, 0))
      .mockResolvedValueOnce(pageOf(Array.from({ length: 11 }, (_, i) => resumableRow({ session_id: `uuid-last-${i}`, summary: `末页 ${i}` })), 61, 50))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const tree = wrapper.find('[data-testid="chat-tree"]')
    const el = tree.element as HTMLElement
    Object.defineProperty(el, 'scrollHeight', { value: 1000, configurable: true })
    Object.defineProperty(el, 'clientHeight', { value: 400, configurable: true })
    el.scrollTop = 600
    await tree.trigger('scroll')
    await flush()
    expect(listResumableSessions).toHaveBeenLastCalledWith('ag-1', '/x/hermes', { offset: 50, limit: 50, subtree: false })
    expect(folderOf(wrapper, '/x/hermes').findAll('[data-testid="chat-row"]').length).toBe(61)

    await tree.trigger('scroll')
    await flush()
    expect(listResumableSessions).toHaveBeenCalledTimes(2)
  })

  it('已取过的目录再次展开不重拉（折叠保留已取数据，列表也各取一次）', async () => {
    listAgentFolders.mockResolvedValue([{ folder: '/y/blog', count: 1 }])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    expect(listResumableSessions).toHaveBeenCalledTimes(1)
    const folderCalls = () => listConversations.mock.calls.filter((call) => call[0]?.folder === '/x/hermes').length
    expect(folderCalls()).toBe(1)

    await expandFolder(wrapper, '/x/hermes') // 折叠
    await expandFolder(wrapper, '/x/hermes') // 再展开
    expect(listResumableSessions, '不重拉').toHaveBeenCalledTimes(1)
    expect(folderCalls()).toBe(1)

    await expandFolder(wrapper, '/y/blog')
    expect(listResumableSessions).toHaveBeenCalledTimes(2)
  })

  it('一行一对话：同一 conversation_id 的扫描条目并到已知对话上，不标只在电脑上', async () => {
    stubConversations([conversationRow({ id: 'conv-1', title: '同一个对话', session_key: 'same-key' })])
    listResumableSessions.mockResolvedValue(
      pageOf([resumableRow({ session_id: 'same-key', conversation_id: 'conv-1', summary: '电脑上的同一对话' })]),
    )
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const rows = folderOf(wrapper, '/x/hermes').findAll('[data-testid="chat-row"]')
    expect(rows).toHaveLength(1)
    expect(rows[0]!.text()).toContain('同一个对话')
    expect(rows[0]!.attributes('data-kind')).toBe('known')
    expect(rows[0]!.find('[data-testid="chat-row-computer"]').exists(), '同一条对话不标只在电脑上').toBe(false)
  })

  it('每行显示状态词：电脑上在跑 / 电脑上在等你回话 / 网页上在跑 / 没在跑（后跟时间）', async () => {
    const updated = new Date(Date.now() - 2 * 60_000).toISOString()
    stubConversations([
      conversationRow({ id: 'c-local-run', title: '本地在跑', driver: { state: 'local_running', agent_online: true, updated_at: updated } }),
      conversationRow({ id: 'c-local-wait', title: '本地等回话', driver: { state: 'local_waiting', agent_online: true, updated_at: updated } }),
      conversationRow({ id: 'c-web-run', title: '网页在跑', state: 'running', driver: { state: 'web_running', agent_online: true, updated_at: updated } }),
      conversationRow({ id: 'c-none', title: '空闲对话', driver: { state: 'none', agent_online: true, updated_at: updated } }),
    ])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const byId = new Map(wrapper.findAll('[data-testid="chat-row"]').map((node) => [node.attributes('data-session-id'), node]))
    expect(byId.get('c-local-run')!.find('[data-testid="chat-row-state"]').text()).toBe('电脑上在跑')
    expect(byId.get('c-local-run')!.find('[data-testid="chat-row-dot"]').exists()).toBe(true)
    expect(byId.get('c-local-run')!.find('[data-testid="chat-row-stop"]').exists(), '电脑上在跑没有停止键').toBe(false)
    expect(byId.get('c-local-wait')!.find('[data-testid="chat-row-state"]').text()).toBe('电脑上在等你回话')
    expect(byId.get('c-local-wait')!.find('[data-testid="chat-row-dot"]').classes()).toContain('chat-row__dot--waiting')
    expect(byId.get('c-web-run')!.find('[data-testid="chat-row-state"]').text()).toBe('网页上在跑')
    expect(byId.get('c-web-run')!.find('[data-testid="chat-row-stop"]').exists(), '网页上在跑有停止键').toBe(true)
    expect(byId.get('c-none')!.find('[data-testid="chat-row-state"]').text()).toBe('没在跑')
    expect(byId.get('c-none')!.find('[data-testid="chat-row-time"]').exists(), '没在跑后跟最近更新时间').toBe(true)
    expect(byId.get('c-none')!.find('[data-testid="chat-row-dot"]').exists()).toBe(false)
  })

  it('点已知对话行直接进入（电脑上有同条记录也一样），不再有动作面板', async () => {
    stubConversations([conversationRow({ id: 'conv-1', title: '同一个对话' })])
    listResumableSessions.mockResolvedValue(pageOf([resumableRow({ conversation_id: 'conv-1' })]))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    await rowOf(wrapper, '同一个对话').trigger('click')
    await flush()

    expect(wrapper.find('[data-testid="chat-action-panel"]').exists()).toBe(false)
    expect(wrapper.emitted('open')?.[0]).toEqual(['conv-1'])
    expect(followLocalSession).not.toHaveBeenCalled()
  })

  it('点只在电脑上的条目：先建只读跟随行再打开跟随行', async () => {
    listResumableSessions.mockResolvedValue(
      pageOf([resumableRow({ session_id: 'uuid-only', summary: '只在电脑上', folder: '/x/hermes', interactive: false })]),
    )
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    await rowOf(wrapper, '只在电脑上').trigger('click')
    await flush()

    expect(followLocalSession).toHaveBeenCalledWith({ agent_id: 'ag-1', session_key: 'uuid-only', cwd: '/x/hermes' })
    expect(wrapper.emitted('open')?.[0]).toEqual(['follow-row-1'])
  })

  it('电脑条目（interactive 两种取值）都标只在电脑上', async () => {
    listResumableSessions.mockResolvedValue(
      pageOf([
        resumableRow({ session_id: 'uuid-interactive', summary: '交互会话记录', interactive: true }),
        resumableRow({ session_id: 'uuid-managed', summary: '托管会话记录', interactive: false }),
      ]),
    )
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    for (const marker of ['交互会话记录', '托管会话记录']) {
      const row = rowOf(wrapper, marker)
      expect(row.find('[data-testid="chat-row-computer"]').text(), `${marker} 标只在电脑上`).toBe('只在电脑上')
    }
  })

  it('离线助手：有文件夹索引仍可展开，stale 扫描结果在目录下说明，刷新后只在电脑上的行不丢', async () => {
    listAgentProxies.mockResolvedValue([proxyRow({ online: false })])
    listAgentFolders.mockResolvedValue([{ folder: '/x/hermes', count: 1 }])
    stubConversations([conversationRow({ id: 'conv-1', title: '已知对话' })])
    listResumableSessions.mockResolvedValue(
      pageOf([resumableRow({ session_id: 'uuid-only', summary: '只在电脑上的旧对话' })], 1, 0, {
        stale: true,
        scanned_at: '2026-12-20T00:00:00Z',
      }),
    )
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/x/hermes', { offset: 0, limit: 50, subtree: false })
    expect(rowOf(wrapper, '只在电脑上的旧对话').exists()).toBe(true)
    const stale = folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-stale"]')
    expect(stale.exists(), 'stale=true 时在目录下给说明').toBe(true)
    expect(stale.text().length).toBeGreaterThan(0)

    // 刷新（清缓存并重取）：离线仍拿 stale 快照，展开状态与扫描条目都不丢。
    await wrapper.find('[data-testid="chat-refresh"]').trigger('click')
    await flush(8)
    expect(folderOf(wrapper, '/x/hermes').attributes('data-expanded')).toBe('true')
    expect(rowOf(wrapper, '只在电脑上的旧对话').exists(), '刷新后只在电脑上的行不丢').toBe(true)
    expect(folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-stale"]').exists()).toBe(true)
  })

  it('离线且服务端没有快照（409 agent_offline）：展开不报错、不 toast，已知对话照常显示', async () => {
    listAgentProxies.mockResolvedValue([proxyRow({ online: false })])
    listAgentFolders.mockResolvedValue([{ folder: '/x/hermes', count: 1 }])
    stubConversations([conversationRow({ id: 'conv-1', title: '已知对话' })])
    listResumableSessions.mockRejectedValue(new ApiError(409, 'agent_offline', '远程助手不在线'))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    expect(listResumableSessions, '离线也允许请求扫描快照').toHaveBeenCalledWith('ag-1', '/x/hermes', { offset: 0, limit: 50, subtree: false })
    expect(folderOf(wrapper, '/x/hermes').attributes('data-expandable')).toBe('true')
    expect(folderOf(wrapper, '/x/hermes').attributes('data-expanded')).toBe('true')
    expect(rowOf(wrapper, '已知对话').exists()).toBe(true)
    expect(showToastMock, '409 agent_offline 不报错').not.toHaveBeenCalled()
  })

  it('目录对话超过一页：给加载更多入口，加载下一页后合并，扫描条目随之认领', async () => {
    const first = Array.from({ length: 100 }, (_, i) => conversationRow({ id: `conv-${i}`, title: `对话 ${i}` }))
    const second = conversationRow({ id: 'conv-101', title: '' })
    const scan = resumableRow({ session_id: 'uuid-101', conversation_id: 'conv-101', summary: '电脑上的第二页记录' })
    listConversations.mockImplementation(async (query) => {
      if (query.open === true || query.open === 1) return conversationPage([])
      if (query.folder === '/x/hermes') {
        const page = query.page ?? 1
        return page <= 1 ? conversationPage(first, 101, 1, 100) : conversationPage([second], 101, page, 100)
      }
      return conversationPage([...first, second], 101, 1, 50)
    })
    listResumableSessions.mockResolvedValue(pageOf([scan], 1))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const rowsBefore = folderOf(wrapper, '/x/hermes').findAll('[data-testid="chat-row"]')
    expect(rowsBefore.length).toBe(100)
    expect(rowsBefore.some((row) => row.text().includes('电脑上的第二页记录'))).toBe(false)
    const more = folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-more"]')
    expect(more.exists(), '还有下一页对话时给加载更多入口').toBe(true)

    await more.trigger('click')
    await flush()
    expect(listConversations).toHaveBeenCalledWith({ agent_id: 'ag-1', folder: '/x/hermes', subtree: 0, page: 2, limit: 100 })
    const rowsAfter = folderOf(wrapper, '/x/hermes').findAll('[data-testid="chat-row"]')
    expect(rowsAfter.length).toBe(101)
    const claimed = rowsAfter.find((row) => row.attributes('data-session-id') === 'conv-101')
    expect(claimed, '第二页的对话出现').toBeDefined()
    expect(claimed!.attributes('data-kind')).toBe('known')
    expect(claimed!.text()).toContain('电脑上的第二页记录')
    expect(folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-more"]').exists()).toBe(false)
  })

  it('文件夹不在助手的允许范围：不发请求、不提示、不可展开，只渲染已知对话', async () => {
    stubConversations([conversationRow({ id: 'sess-out', cwd: '/outside/dir', title: '范围外的对话' })])
    listAgentFolders.mockResolvedValue([{ folder: '/x/hermes', count: 1 }])
    const wrapper = mountSidebar()
    await flush()

    const folder = folderOf(wrapper, '/outside/dir')
    expect(folder.exists(), '范围外目录来自对话 cwd，仍在树里').toBe(true)
    expect(folder.attributes('data-expandable')).toBe('false')
    expect(folder.find('[data-testid="chat-folder-arrow"]').exists(), '不给展开箭头').toBe(false)
    expect(rowOf(wrapper, '范围外的对话').exists(), '已知对话照常显示').toBe(true)

    await folder.find('[data-testid="chat-folder-head"]').trigger('click')
    await flush()
    expect(listResumableSessions).not.toHaveBeenCalled()
    expect(listConversations.mock.calls.some((call) => call[0]?.folder === '/outside/dir')).toBe(false)
    expect(showToastMock).not.toHaveBeenCalled()
  })
})

describe('行级停止与结束（票 45 ⑥ / 票 60）', () => {
  it('成功不提示；落定前再点不会重复中断（等状态变化才解除）', async () => {
    stubConversations([
      conversationRow({ id: 'sess-a', state: 'running', session_key: 'key-a', driver: { state: 'web_running', agent_online: true, updated_at: new Date().toISOString() } }),
    ])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const stop = () => rowOf(wrapper, 'hermes').find('[data-testid="chat-row-stop"]').trigger('click')
    await stop()
    await flush()
    expect(interruptSession).toHaveBeenCalledWith('sess-a')
    expect(showToastMock, '成功不提示').not.toHaveBeenCalled()
    const stopButton = rowOf(wrapper, 'hermes').find('[data-testid="chat-row-stop"]')
    expect(stopButton.attributes('data-busy')).toBe('true')
    expect(stopButton.attributes('disabled')).toBeDefined()

    await stop()
    await flush()
    expect(interruptSession).toHaveBeenCalledTimes(1)
  })

  it('失败 toast 服务端文案，且仍可重试', async () => {
    stubConversations([
      conversationRow({ id: 'sess-a', state: 'running', session_key: 'key-a', driver: { state: 'web_running', agent_online: true, updated_at: new Date().toISOString() } }),
    ])
    interruptSession.mockRejectedValue(new ApiError(409, 'agent_offline', '连接被掐断了'))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const stop = () => rowOf(wrapper, 'hermes').find('[data-testid="chat-row-stop"]').trigger('click')
    await stop()
    await flush()
    expect(showToastMock).toHaveBeenCalledWith('连接被掐断了')

    await stop()
    await flush()
    expect(interruptSession, '失败不落定，允许重试').toHaveBeenCalledTimes(2)
  })
})

describe('全屏与两层助手列表（票 45 ⑧；票 52 修订）', () => {
  it('不支持全屏的环境也渲染按钮（票 61）；支持时渲染并可切换', async () => {
    let wrapper = mountSidebar()
    await flush()
    expect(wrapper.find('[data-testid="chat-fullscreen"]').exists()).toBe(true)
    wrapper.unmount()

    const request = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(document, 'fullscreenEnabled', { value: true, configurable: true })
    Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
    Object.defineProperty(document.documentElement, 'requestFullscreen', { value: request, configurable: true })
    wrapper = mountSidebar()
    await flush()
    await wrapper.find('[data-testid="chat-fullscreen"]').trigger('click')
    await flush()
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('第一层：助手列表含离线助手，对话数取接口 total，进行中按驱动状态；点行进第二层', async () => {
    listAgentProxies.mockResolvedValue([
      proxyRow({ agent_id: 'ag-1', name: '工作机', folders: ['/x/hermes', '/y/blog'], running_sessions: 0 }),
      proxyRow({ agent_id: 'ag-2', name: '备用机', online: false, folders: ['/q/one'], running_sessions: 0 }),
    ])
    listConversations.mockImplementation(async (query) => {
      if (query.open === true || query.open === 1) return conversationPage([])
      if (query.agent_id === 'ag-1') {
        return conversationPage(
          [
            conversationRow({ id: 's1', title: 'A', driver: { state: 'web_running', agent_online: true, updated_at: new Date().toISOString() } }),
            conversationRow({ id: 's2', title: 'B' }),
          ],
          2,
        )
      }
      return conversationPage([conversationRow({ id: 's3', agent_id: 'ag-2', title: 'C' })], 3)
    })
    const wrapper = mountSidebar('', '')
    await flush()

    const rows = wrapper.findAll('[data-testid="chat-agent-row"]')
    expect(rows).toHaveLength(2)
    const first = rows[0]!
    expect(first.find('[data-testid="chat-agent-name"]').text()).toBe('工作机')
    expect(first.find('[data-testid="chat-agent-dot"]').attributes('data-online')).toBe('true')
    expect(first.find('[data-testid="chat-agent-count"]').text()).toContain('2 个对话')
    expect(first.find('[data-testid="chat-agent-count"]').text()).toContain('1 个进行中')
    expect(rows[1]!.find('[data-testid="chat-agent-dot"]').attributes('data-online'), '离线也列出').toBe('false')
    expect(rows[1]!.find('[data-testid="chat-agent-offline-row"]').text()).toBe('离线')
    expect(rows[1]!.find('[data-testid="chat-agent-count"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-tree"]').exists()).toBe(false)
    expect(listAgentFolders).not.toHaveBeenCalled()

    await first.trigger('click')
    expect(wrapper.emitted('selectAgent')?.[0]).toEqual(['ag-1'])
  })

  it('选中的助手行带浅色底（平面行解剖）', () => {
    const wrapper = mountWithApp(ChatAgentList, {
      props: {
        proxies: [proxyRow({ agent_id: 'ag-1', name: '工作机' }), proxyRow({ agent_id: 'ag-2', name: '备用机' })],
        counts: {},
        activeCounts: {},
        selectedId: 'ag-2',
      },
    }) as VueWrapper
    const selected = wrapper.find('[data-testid="chat-agent-row"][data-agent-id="ag-2"]')
    expect(selected.classes()).toContain('chat-agent-list__row--selected')
    expect(wrapper.find('[data-testid="chat-agent-row"][data-agent-id="ag-1"]').classes()).not.toContain('chat-agent-list__row--selected')
  })

  it('单助手时第一层仍显示，不自动进入', async () => {
    const wrapper = mountSidebar('', '')
    await flush()
    expect(wrapper.findAll('[data-testid="chat-agent-row"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="chat-tree"]').exists()).toBe(false)
  })

  it('深链 agentID：直接进入该助手的树，返回行发出 backAgents', async () => {
    const wrapper = mountSidebar('', 'ag-1')
    await flush()
    expect(wrapper.find('[data-testid="chat-agent-list"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-agent-title"]').text()).toBe('工作机')
    expect(wrapper.find('[data-testid="chat-tree"]').exists()).toBe(true)

    await wrapper.find('[data-testid="chat-agent-back"]').trigger('click')
    expect(wrapper.emitted('backAgents')).toHaveLength(1)
  })

  it('树层不常驻助手列表：返回回第一层', async () => {
    const wrapper = mountSidebar('', 'ag-1')
    await flush()
    expect(wrapper.find('[data-testid="chat-agent-list"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-agent-back"]').exists()).toBe(true)

    await wrapper.find('[data-testid="chat-agent-back"]').trigger('click')
    expect(wrapper.emitted('backAgents')).toHaveLength(1)
    expect(wrapper.emitted('selectAgent')).toBeUndefined()
  })

  it('两个助手同名文件夹：进入不同助手看到不同的对话与计数', async () => {
    listAgentProxies.mockResolvedValue([
      proxyRow({ agent_id: 'ag-1', name: '工作机', folders: ['/x/hermes'] }),
      proxyRow({ agent_id: 'ag-2', name: '备用机', folders: ['/x/hermes'] }),
    ])
    listConversations.mockImplementation(async (query) => {
      if (query.open === true || query.open === 1) return conversationPage([])
      const items =
        query.agent_id === 'ag-1'
          ? [conversationRow({ id: 'sess-a', title: 'A 的对话', cwd: '/x/hermes' })]
          : [conversationRow({ id: 'sess-b', title: 'B 的对话', cwd: '/x/hermes', agent_id: 'ag-2' })]
      return conversationPage(items)
    })
    listAgentFolders.mockImplementation(async (agentId: string) => [
      { folder: '/x/hermes', count: agentId === 'ag-1' ? 3 : 5 },
    ])
    listResumableSessions.mockImplementation(async (agentId: string) => pageOf([], agentId === 'ag-1' ? 3 : 5))

    const first = mountSidebar('', 'ag-1')
    await flush()
    await expandFolder(first, '/x/hermes')
    expect(first.findAll('[data-testid="chat-row"]').map((row) => row.attributes('data-session-id'))).toEqual(['sess-a'])
    expect(folderOf(first, '/x/hermes').find('[data-testid="chat-folder-count"]').text()).toBe('3')
    first.unmount()

    const second = mountSidebar('', 'ag-2')
    await flush()
    await expandFolder(second, '/x/hermes')
    expect(second.findAll('[data-testid="chat-row"]').map((row) => row.attributes('data-session-id'))).toEqual(['sess-b'])
    expect(folderOf(second, '/x/hermes').find('[data-testid="chat-folder-count"]').text()).toBe('5')
    expect(listConversations).toHaveBeenCalledWith({ agent_id: 'ag-1', folder: '/x/hermes', subtree: 0, limit: 100 })
    expect(listConversations).toHaveBeenCalledWith({ agent_id: 'ag-2', folder: '/x/hermes', subtree: 0, limit: 100 })
  })

  it('没有助手：第一层给引导与接入码入口', async () => {
    listAgentProxies.mockResolvedValue([])
    const wrapper = mountSidebar('', '')
    await flush()
    expect(wrapper.find('[data-testid="chat-agent-guide"]').exists()).toBe(true)
    await wrapper.find('[data-testid="chat-agent-guide-access"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/tokens')
  })
})

describe('加载失败与重试（能力保留）', () => {
  it('首页加载失败：错误态与重试入口；重试成功后渲染树', async () => {
    listConversations.mockRejectedValueOnce(new ApiError(500, 'internal', '出了点问题'))
    const wrapper = mountSidebar()
    await flush(8)
    expect(wrapper.find('[data-testid="chat-list-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-folder"]').exists()).toBe(false)

    await wrapper.find('[data-testid="chat-list-retry"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="chat-list-error"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-folder"]').exists()).toBe(true)
  })
})

describe('刷新、新对话与停止全部（票 45 能力保留）', () => {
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
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/x/hermes', { offset: 0, limit: 50, subtree: false })
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/y/blog', { offset: 0, limit: 50, subtree: false })
    expect(listResumableSessions.mock.calls.filter((call) => call[2]?.offset === 0)).toHaveLength(4)
  })

  it('新对话按钮打开面板：选文件夹、填第一条消息、创建后进入对话', async () => {
    const wrapper = mountSidebar()
    await flush()
    await wrapper.find('[data-testid="chat-new-session"]').trigger('click')
    await flush()
    const panel = wrapper.find('[data-testid="chat-new-panel"]')
    expect(panel.exists()).toBe(true)

    await panel.find('[data-testid="chat-new-root"]').trigger('click')
    await flush()
    await panel.find('[data-testid="chat-new-text"]').setValue('把登录页修好')
    await panel.find('[data-testid="chat-new-submit"]').trigger('click')
    await flush(8)

    expect(createAgentSession).toHaveBeenCalledWith({ agent_id: 'ag-1', folder: '/x/hermes', text: '把登录页修好', auth: undefined })
    expect(wrapper.emitted('open')?.[0]).toEqual(['cs-new'])
  })

  it('停止全部：收进“⋯”菜单（票 55），确认后调用并按条数提示', async () => {
    const wrapper = mountSidebar()
    await flush()
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(false)
    await wrapper.find('[data-testid="chat-agent-menu"]').trigger('click')
    await wrapper.find('[data-testid="chat-stop-all"]').trigger('click')
    await flush(8)
    expect(showConfirmDialogMock).toHaveBeenCalledTimes(1)
    expect(stopAllAgentSessions).toHaveBeenCalledTimes(1)
    expect(showToastMock.mock.calls.some((call) => String(call[0]).includes('已停止 1 个远程对话'))).toBe(true)
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(false)
  })

  it('助手离线：第二层给提示行，“⋯”菜单整个不出现', async () => {
    listAgentProxies.mockResolvedValue([proxyRow({ online: false })])
    const wrapper = mountSidebar('', 'ag-1')
    await flush()
    expect(wrapper.find('[data-testid="chat-agent-offline"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-agent-menu"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(false)
  })
})