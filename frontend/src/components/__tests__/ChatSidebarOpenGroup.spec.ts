// 置顶组“打开着的对话”与树里的“结束”按钮用例（票 60，spec 决策 67；
// 票 68 数据源换成 listConversations({agent_id, open: 1, limit: 100})）：
// 该助手名下还占着进程的对话平铺在树的最上面——活跃在前、空闲在后，组头
// 标条数，没有就整组不渲染；组里每行都有“结束”（空闲行只有它），网页上
// 在跑的行另有 ■ 停止这一轮（只看 web_running）；树里 cancellable 的行加
// “结束”。结束走 stopSession（POST /sessions/{id}/stop），在途禁用防重复，
// 失败 toast 服务端文案。端点全部 mock。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ChatSidebar from '@/components/ChatSidebar.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { resetOpenGroupCache } from '@/components/useChatOpenGroup'
import { mountWithApp } from '@/test-utils/mount'
import { ApiError } from '@/api/client'
import type { Conversation, ConversationPage } from '@/api/conversationSchema'
import type { AgentProxy, ResumablePage, ResumableSession } from '@/api/schema'
import * as agentConversations from '@/api/agentConversations'
import * as endpoints from '@/api/endpoints'

const showToastMock = vi.hoisted(() => vi.fn())

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock }
})

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: pushMock }) }))

vi.mock('@/api/agentConversations', () => ({ listConversations: vi.fn() }))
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

const listConversations = vi.mocked(agentConversations.listConversations)
const listAgentProxies = vi.mocked(endpoints.listAgentProxies)
const listAgentFolders = vi.mocked(endpoints.listAgentFolders)
const listResumableSessions = vi.mocked(endpoints.listResumableSessions)
const stopSession = vi.mocked(endpoints.stopSession)
const interruptSession = vi.mocked(endpoints.interruptSession)

async function flush(times = 5): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

// flushFake 假时钟下的冲刷：flush 的 setTimeout 版在假钟下永不返回，这里
// 用 advanceTimersByTimeAsync 一路推微任务与到点定时器。
async function flushFake(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) await vi.advanceTimersByTimeAsync(50)
}

function proxyRow(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return { agent_id: 'ag-1', name: '工作机', online: true, folders: ['/x/hermes'], running_sessions: 0, ...overrides }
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
    driver: { state: 'none', agent_online: true, updated_at: new Date(Date.now() - 60_000).toISOString() },
    created_at: '2026-01-01T00:00:00Z',
    agent_id: 'ag-1',
    row_ids: ['web-a'],
    ...overrides,
  }
}

// webRow 网页上在跑的对话（state 给 running/waiting，driver=web_running）：
// 活跃行有停止键。
function webRow(overrides: Partial<Conversation> = {}): Conversation {
  return conversationRow({
    state: 'running',
    driver: { state: 'web_running', agent_online: true, updated_at: new Date(Date.now() - 60_000).toISOString() },
    ...overrides,
  })
}

function conversationPage(items: Conversation[], total = items.length): ConversationPage {
  return { items, total, page: 1, limit: 50 }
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

function pageOf(items: ResumableSession[]): ResumablePage {
  return { items, total: items.length, offset: 0, limit: 50 }
}

// stubConversations open 是 {open:1} 查询（置顶组）看到的数据；tree 是
// 首屏与目录查询（按 cwd 过滤）看到的数据。
function stubConversations(open: Conversation[], tree: Conversation[] = []): void {
  listConversations.mockImplementation(async (query) => {
    if (query.open === true || query.open === 1) return conversationPage(open)
    const folder = query.folder ?? ''
    if (folder !== '') return conversationPage(tree.filter((item) => item.cwd === folder))
    return conversationPage(tree)
  })
}

function mountSidebar(): VueWrapper {
  return mountWithApp(ChatSidebar, { props: { currentId: '', agentID: 'ag-1' } }) as VueWrapper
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
  resetOpenGroupCache() // 置顶组快照缓存是模块级：用例间必须清掉
  pushMock.mockReset()
  showToastMock.mockReset()
  for (const fn of [listConversations, listAgentProxies, listAgentFolders, listResumableSessions, stopSession, interruptSession]) {
    fn.mockReset()
  }
  listAgentProxies.mockResolvedValue([proxyRow()])
  listAgentFolders.mockResolvedValue([])
  listResumableSessions.mockResolvedValue(pageOf([]))
  stopSession.mockResolvedValue(undefined)
  interruptSession.mockResolvedValue(undefined)
})

describe('置顶组“打开着的对话”（票 60；票 68）', () => {
  it('打开着的对话平铺在树的最上面：活跃在前空闲在后，组头标条数；数据源是 open=1', async () => {
    stubConversations(
      [
        conversationRow({ id: 'idle-old', state: 'idle', title: '空闲旧', driver: { state: 'none', agent_online: true, updated_at: '2026-12-19T10:00:00Z' } }),
        conversationRow({ id: 'idle-new', state: 'idle', title: '空闲新', driver: { state: 'none', agent_online: true, updated_at: '2026-12-19T11:30:00Z' } }),
        conversationRow({ id: 'waiting', state: 'waiting', title: '等你确认', driver: { state: 'web_running', agent_online: true, updated_at: '2026-12-19T09:00:00Z' } }),
        conversationRow({ id: 'running', state: 'running', title: '运行中', driver: { state: 'web_running', agent_online: true, updated_at: '2026-12-19T08:00:00Z' } }),
      ],
      [conversationRow()],
    )
    const wrapper = mountSidebar()
    await flush()

    expect(listConversations).toHaveBeenCalledWith({ agent_id: 'ag-1', open: 1, limit: 100 })
    const group = wrapper.find('[data-testid="chat-open-group"]')
    expect(group.exists(), '有打开着的对话：整组渲染').toBe(true)
    expect(group.find('[data-testid="chat-open-count"]').text()).toBe('4')
    const titles = wrapper.findAll('[data-testid="chat-open-row"]').map((rowEl) => rowEl.find('[data-testid="chat-row-name"]').text())
    expect(titles, '运行中/等你确认在前、空闲在后，组内按最近活动倒序').toEqual([
      '等你确认',
      '运行中',
      '空闲新',
      '空闲旧',
    ])
  })

  it('组里网页上在跑的活跃行有 ■ 停止这一轮与结束两个键，没在跑的行只有结束', async () => {
    stubConversations(
      [
        webRow({ id: 'running', title: '运行中' }),
        conversationRow({ id: 'idle', state: 'idle', title: '空闲', driver: { state: 'none', agent_online: true, updated_at: new Date().toISOString() } }),
      ],
      [],
    )
    const wrapper = mountSidebar()
    await flush()

    const rows = wrapper.findAll('[data-testid="chat-open-row"]')
    expect(rows).toHaveLength(2)
    const byId = new Map(rows.map((rowEl) => [rowEl.attributes('data-session-id'), rowEl]))
    expect(byId.get('running')!.find('[data-testid="chat-row-stop"]').exists(), '活跃行有停止这一轮').toBe(true)
    expect(byId.get('running')!.find('[data-testid="chat-row-end"]').exists(), '活跃行有结束').toBe(true)
    expect(byId.get('idle')!.find('[data-testid="chat-row-stop"]').exists(), '空闲行没有停止这一轮').toBe(false)
    expect(byId.get('idle')!.find('[data-testid="chat-row-end"]').exists(), '空闲行有结束').toBe(true)
  })

  it('没有打开着的对话：整组不渲染', async () => {
    stubConversations([], [conversationRow()])
    const wrapper = mountSidebar()
    await flush()

    expect(wrapper.find('[data-testid="chat-open-group"]').exists()).toBe(false)
  })

  it('点结束调 stopSession；请求在途时结束键禁用防重复', async () => {
    let release = () => {}
    const gate = new Promise<void>((resolve) => {
      release = resolve
    })
    stopSession.mockImplementation(() => gate)
    stubConversations([webRow({ id: 'running', title: '运行中' })], [])
    const wrapper = mountSidebar()
    await flush()

    const endButton = wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-end"]')
    await endButton.trigger('click')
    expect(stopSession).toHaveBeenCalledTimes(1)
    expect(stopSession).toHaveBeenCalledWith('running')
    expect(
      wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-end"]').attributes('disabled'),
      '在途时禁用防重复',
    ).toBeDefined()

    release()
    await flush()
    // 乐观摘行（票 60）：结束成功即从组里消失，不等状态事件回流。
    expect(wrapper.find('[data-testid="chat-open-group"]').exists()).toBe(false)
  })

  it('结束失败：toast 服务端文案（离线 409 等），不静默', async () => {
    stopSession.mockRejectedValue(new ApiError(409, 'agent_offline', '远程助手不在线'))
    stubConversations([webRow({ id: 'running', title: '运行中' })], [])
    const wrapper = mountSidebar()
    await flush()

    await wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-end"]').trigger('click')
    await flush()
    expect(showToastMock).toHaveBeenCalledWith('远程助手不在线')
  })

  it('结束成功：行立刻消失；延迟强刷以服务端为准（重新打开的行会回来）', async () => {
    vi.useFakeTimers()
    try {
      const running = webRow({ id: 'running', title: '运行中' })
      stubConversations([running], [])
      const wrapper = mountSidebar()
      await flushFake()
      expect(wrapper.find('[data-testid="chat-open-row"]').exists()).toBe(true)

      await wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-end"]').trigger('click')
      await flushFake(3)
      expect(stopSession).toHaveBeenCalledWith('running')
      // 乐观摘行：点完即走，不等状态事件（session_ended 不触发轮次信号）。
      expect(wrapper.find('[data-testid="chat-open-group"]').exists()).toBe(false)

      // 延迟强刷到达前给服务端换数据：这条对话又被新消息重新打开。强刷
      // 返回以服务端为准——永久落定标记会把它卡住。
      stubConversations([running], [])
      await vi.advanceTimersByTimeAsync(1600)
      await flushFake()
      expect(wrapper.find('[data-testid="chat-open-row"]').exists(), '重新打开的行回到组里').toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('组里点 ■ 只打断这一轮：行仍留在组内', async () => {
    stubConversations([webRow({ id: 'running', title: '运行中' })], [])
    const wrapper = mountSidebar()
    await flush()

    await wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-stop"]').trigger('click')
    await flush()
    expect(interruptSession).toHaveBeenCalledWith('running')
    expect(wrapper.find('[data-testid="chat-open-row"]').exists(), '打断不结束进程，行留在组里').toBe(true)
  })

  it('运行中的行点结束：结束前自己的轮次信号（取数时仍是活跃）不会让行闪回', async () => {
    vi.useFakeTimers()
    try {
      const running = webRow({ id: 'running', title: '运行中' })
      stubConversations([running], [])
      const wrapper = mountWithApp(ChatSidebar, {
        props: { currentId: '', agentID: 'ag-1', refreshToken: 0 },
      }) as VueWrapper
      await flushFake()
      await wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-end"]').trigger('click')
      await flushFake(2)
      expect(wrapper.find('[data-testid="chat-open-row"]').exists()).toBe(false)

      // 打断先吐 result → 轮次信号 → 取数时这一行还在 open 列表里。早清
      // 乐观标记会让行闪回——标记只能由定时器那次强刷解除。
      await wrapper.setProps({ refreshToken: 1 })
      await flushFake(3)
      expect(wrapper.find('[data-testid="chat-open-row"]').exists(), '轮次信号不得解除乐观标记').toBe(false)

      // 定时强刷到达，服务端仍报打开着 → 回到组里。
      await vi.advanceTimersByTimeAsync(1600)
      await flushFake(3)
      expect(wrapper.find('[data-testid="chat-open-row"]').exists()).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('结束前在途的取数晚于定时强刷返回：迟到回应丢弃，空闲行不卡回组里', async () => {
    vi.useFakeTimers()
    try {
      const idleRow = conversationRow({ id: 'idle', state: 'idle', title: '空闲', driver: { state: 'none', agent_online: true, updated_at: new Date().toISOString() } })
      let openCalls = 0
      const pendingOpen: Array<(page: ConversationPage) => void> = []
      listConversations.mockImplementation((query) => {
        if (query.open === true || query.open === 1) {
          openCalls += 1
          if (openCalls === 1) return Promise.resolve(conversationPage([idleRow])) // 初始装配：行在组里
          return new Promise<ConversationPage>((resolve) => {
            pendingOpen.push(resolve)
          })
        }
        return Promise.resolve(conversationPage([]))
      })
      const wrapper = mountWithApp(ChatSidebar, {
        props: { currentId: '', agentID: 'ag-1', refreshToken: 0 },
      }) as VueWrapper
      await flushFake()
      expect(wrapper.find('[data-testid="chat-open-row"]').exists()).toBe(true)

      // 结束之前已在途的一次取数（轮次信号触发，挂起不返回）。
      await wrapper.setProps({ refreshToken: 1 })
      await flushFake()
      expect(pendingOpen, '这一次取数挂起').toHaveLength(1)

      // 点结束：调度 1.5s 后的强刷。
      await wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-end"]').trigger('click')
      await flushFake(2)
      expect(wrapper.find('[data-testid="chat-open-row"]').exists()).toBe(false)

      // 定时强刷发起（第二次 open 取数），以服务端为准：这条已结束，返回空。
      await vi.advanceTimersByTimeAsync(1600)
      await flushFake(2)
      expect(pendingOpen).toHaveLength(2)
      pendingOpen[1]!(conversationPage([]))
      await flushFake(3)

      // 迟到的旧取数返回：旧快照里这一行还在，必须在序号检查处丢弃。
      pendingOpen[0]!(conversationPage([idleRow]))
      await flushFake(3)
      expect(wrapper.find('[data-testid="chat-open-row"]').exists(), '迟到的旧快照不得让行回到组里').toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('树里的结束按钮（票 60；票 68）', () => {
  it('网页上在跑的树行有停止与结束键；电脑上在跑与没在跑的行没有', async () => {
    const treeRows = [
      webRow({ id: 'running', title: '树运行中' }),
      webRow({ id: 'waiting', state: 'waiting', title: '树等你确认' }),
      conversationRow({ id: 'local', state: 'running', title: '树电脑在跑', driver: { state: 'local_running', agent_online: true, updated_at: new Date().toISOString() } }),
      conversationRow({ id: 'idle', state: 'idle', title: '树空闲', driver: { state: 'none', agent_online: true, updated_at: new Date().toISOString() } }),
    ]
    stubConversations([], treeRows)
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const byId = new Map(
      wrapper.findAll('[data-testid="chat-row"]').map((rowEl) => [rowEl.attributes('data-session-id'), rowEl]),
    )
    expect(byId.get('running')!.find('[data-testid="chat-row-stop"]').exists(), '网页运行中有停止这一轮').toBe(true)
    expect(byId.get('running')!.find('[data-testid="chat-row-end"]').exists(), '网页运行中有结束').toBe(true)
    expect(byId.get('waiting')!.find('[data-testid="chat-row-end"]').exists(), '网页等你确认有结束').toBe(true)
    expect(byId.get('local')!.find('[data-testid="chat-row-stop"]').exists(), '电脑上在跑没有停止键').toBe(false)
    expect(byId.get('local')!.find('[data-testid="chat-row-end"]').exists(), '电脑上在跑没有结束键').toBe(false)
    expect(byId.get('idle')!.find('[data-testid="chat-row-stop"]').exists()).toBe(false)
    expect(byId.get('idle')!.find('[data-testid="chat-row-end"]').exists(), '没在跑的行不加按钮').toBe(false)
  })

  it('只在电脑上的行（可续开扫描带回）没有结束与停止键', async () => {
    stubConversations([], [conversationRow()])
    listResumableSessions.mockResolvedValue(pageOf([resumableRow({ session_id: 'uuid-only-computer' })]))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const computer = wrapper.find('[data-testid="chat-row"][data-session-id="uuid-only-computer"]')
    expect(computer.exists()).toBe(true)
    expect(computer.find('[data-testid="chat-row-end"]').exists()).toBe(false)
    expect(computer.find('[data-testid="chat-row-stop"]').exists()).toBe(false)
  })

  it('树里的结束键调用 stopSession（按对话 ID 结束进程）', async () => {
    stubConversations([], [webRow({ id: 'tree-running', title: '树运行中' })])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const row = wrapper.find('[data-testid="chat-row"][data-session-id="tree-running"]')
    await row.find('[data-testid="chat-row-end"]').trigger('click')
    await flush()
    expect(stopSession).toHaveBeenCalledWith('tree-running')
  })
})