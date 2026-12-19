// 置顶组“打开着的对话”与树里的“结束”按钮用例（票 60，spec 决策 67）：
// 该助手名下还占着进程的对话（running/waiting/idle）平铺在树的最上面——
// 活跃在前、空闲在后，组头标条数，没有就整组不渲染；组里每行都有“结束”
// （空闲行只有它），活跃行另有 ■ 停止这一轮；树里运行中/等你确认的行加
// “结束”，空闲行不加。结束走新端点 stopSession（POST /sessions/{id}/stop），
// 在途禁用防重复，失败 toast 服务端文案。端点全部 mock。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ChatSidebar from '@/components/ChatSidebar.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { resetOpenGroupCache } from '@/components/useChatOpenGroup'
import { mountWithApp } from '@/test-utils/mount'
import { ApiError } from '@/api/client'
import type { AgentProxy, ResumablePage, ResumableSession, SessionSummary } from '@/api/schema'
import type { SessionListQuery } from '@/api/endpoints'
import * as endpoints from '@/api/endpoints'

const showToastMock = vi.hoisted(() => vi.fn())

// vant 只替身 showToast（jsdom 里 toast 异步挂载，节点断言不稳）。
vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock }
})

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: pushMock }) }))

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
  // 票 60：结束远程会话的新端点。
  stopSession: vi.fn(),
}))

const listAgentProxies = vi.mocked(endpoints.listAgentProxies)
const listClaudeSessions = vi.mocked(endpoints.listClaudeSessions)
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

function summaryRow(overrides: Partial<SessionSummary> = {}): SessionSummary {
  const base: SessionSummary = {
    id: 'sess-a',
    state: 'idle',
    project_name: 'hermes',
    cwd: '/x/hermes',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    pending_requests: 0,
    last_event_at: new Date(Date.now() - 60_000).toISOString(),
    created_at: '2026-01-01T00:00:00Z',
    source: 'agent',
    session_key: 'key-a',
    token_name: '工作机',
    ...overrides,
  }
  return { ...base, title: base.title ?? (overrides.display_name ?? 'hermes') }
}

function resumableRow(overrides: Partial<ResumableSession> = {}): ResumableSession {
  return {
    session_id: 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d',
    display_name: '',
    summary: '电脑上的旧对话',
    created_at: new Date(Date.now() - 5 * 60_000).toISOString(),
    interactive: false,
    folder: '/x/hermes',
    ...overrides,
  }
}

// stubListClaudeSessions 按 state 查询分流：置顶组按三个状态各取一次，树
// 的第一页不带 state（已知行按 cwd 进文件夹）。open 是置顶组将看到的行。
function stubListClaudeSessions(open: SessionSummary[], firstPage: SessionSummary[]): void {
  listClaudeSessions.mockImplementation(async (query: SessionListQuery = {}) => {
    switch (query.state) {
      case 'running':
        return open.filter((item) => item.state === 'running')
      case 'waiting':
        return open.filter((item) => item.state === 'waiting')
      case 'idle':
        return open.filter((item) => item.state === 'idle')
      default:
        return firstPage
    }
  })
}

// mountSidebar 挂侧栏第二层（agentID=ag-1）：置顶组只在这一层出现。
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

function pageOf(items: ResumableSession[]): ResumablePage {
  return { items, total: items.length, offset: 0, limit: 50 }
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  resetChatSidebarCache()
  resetOpenGroupCache() // 置顶组快照缓存是模块级：用例间必须清掉
  pushMock.mockReset()
  showToastMock.mockReset()
  listAgentProxies.mockReset()
  listClaudeSessions.mockReset()
  listAgentFolders.mockReset()
  listResumableSessions.mockReset()
  stopSession.mockReset()
  interruptSession.mockReset()
  listAgentProxies.mockResolvedValue([proxyRow()])
  listAgentFolders.mockResolvedValue([])
  listResumableSessions.mockResolvedValue(pageOf([]))
  stopSession.mockResolvedValue(undefined)
  interruptSession.mockResolvedValue(undefined)
})

describe('置顶组“打开着的对话”（票 60）', () => {
  it('打开着的对话平铺在树的最上面：活跃在前空闲在后，组头标条数', async () => {
    stubListClaudeSessions(
      [
        summaryRow({ id: 'idle-old', state: 'idle', display_name: '空闲旧', last_event_at: '2026-12-19T10:00:00Z' }),
        summaryRow({ id: 'idle-new', state: 'idle', display_name: '空闲新', last_event_at: '2026-12-19T11:30:00Z' }),
        summaryRow({ id: 'waiting', state: 'waiting', display_name: '等你确认', last_event_at: '2026-12-19T09:00:00Z' }),
        summaryRow({ id: 'running', state: 'running', display_name: '运行中', last_event_at: '2026-12-19T08:00:00Z' }),
      ],
      [summaryRow()],
    )
    const wrapper = mountSidebar()
    await flush()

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

  it('组里活跃行有 ■ 停止这一轮与结束两个键，空闲行只有结束', async () => {
    stubListClaudeSessions(
      [
        summaryRow({ id: 'running', state: 'running', display_name: '运行中' }),
        summaryRow({ id: 'idle', state: 'idle', display_name: '空闲' }),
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
    stubListClaudeSessions([], [summaryRow()])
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
    stubListClaudeSessions([summaryRow({ id: 'running', state: 'running', display_name: '运行中' })], [])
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
    stubListClaudeSessions([summaryRow({ id: 'running', state: 'running', display_name: '运行中' })], [])
    const wrapper = mountSidebar()
    await flush()

    await wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-end"]').trigger('click')
    await flush()
    expect(showToastMock).toHaveBeenCalledWith('远程助手不在线')
  })

  it('结束成功：行立刻消失；延迟强刷以服务端为准（重新打开的行会回来）', async () => {
    vi.useFakeTimers()
    try {
      const running = summaryRow({ id: 'running', state: 'running', display_name: '运行中' })
      stubListClaudeSessions([running], [])
      const wrapper = mountSidebar()
      await flushFake()
      expect(wrapper.find('[data-testid="chat-open-row"]').exists()).toBe(true)

      await wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-end"]').trigger('click')
      await flushFake(3)
      expect(stopSession).toHaveBeenCalledWith('running')
      // 乐观摘行：点完即走，不等状态事件（session_ended 不触发轮次信号）。
      expect(wrapper.find('[data-testid="chat-open-group"]').exists()).toBe(false)

      // 延迟强刷到达前给服务端换数据：这条对话又被新消息重新打开（同一行
      // ID 仍是 running）。强刷返回以服务端为准——永久落定标记会把它卡住。
      stubListClaudeSessions([running], [])
      await vi.advanceTimersByTimeAsync(1600)
      await flushFake()
      expect(wrapper.find('[data-testid="chat-open-row"]').exists(), '重新打开的行回到组里').toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('组里点 ■ 只打断这一轮：行仍留在组内', async () => {
    stubListClaudeSessions([summaryRow({ id: 'running', state: 'running', display_name: '运行中' })], [])
    const wrapper = mountSidebar()
    await flush()

    await wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-stop"]').trigger('click')
    await flush()
    expect(interruptSession).toHaveBeenCalledWith('running')
    expect(wrapper.find('[data-testid="chat-open-row"]').exists(), '打断不结束进程，行留在组里').toBe(true)
  })

  it('运行中的行点结束：结束前自己的轮次信号（取数时仍 running）不会让行闪回', async () => {
    vi.useFakeTimers()
    try {
      const running = summaryRow({ id: 'running', state: 'running', display_name: '运行中' })
      stubListClaudeSessions([running], [])
      const wrapper = mountWithApp(ChatSidebar, {
        props: { currentId: '', agentID: 'ag-1', refreshToken: 0 },
      }) as VueWrapper
      await flushFake()
      await wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-end"]').trigger('click')
      await flushFake(2)
      expect(wrapper.find('[data-testid="chat-open-row"]').exists()).toBe(false)

      // 打断先吐 result → 轮次信号 → 取数时这一行还是 running。早清乐观标记
      // 会让行闪回——标记只能由定时器那次强刷解除。
      await wrapper.setProps({ refreshToken: 1 })
      await flushFake(3)
      expect(wrapper.find('[data-testid="chat-open-row"]').exists(), '轮次信号不得解除乐观标记').toBe(false)

      // 定时强刷到达，服务端仍报 running（行被重新打开）→ 回到组里。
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
      const idleRow = summaryRow({ id: 'idle', state: 'idle', display_name: '空闲' })
      let idleCall = 0
      const pendingIdle: Array<(rows: SessionSummary[]) => void> = []
      listClaudeSessions.mockImplementation((query: SessionListQuery = {}) => {
        if (query.state !== 'idle') return Promise.resolve([])
        idleCall += 1
        if (idleCall === 1) return Promise.resolve([idleRow]) // 初始装配：行在组里
        return new Promise<SessionSummary[]>((resolve) => {
          pendingIdle.push(resolve)
        })
      })
      const wrapper = mountWithApp(ChatSidebar, {
        props: { currentId: '', agentID: 'ag-1', refreshToken: 0 },
      }) as VueWrapper
      await flushFake()
      expect(wrapper.find('[data-testid="chat-open-row"]').exists()).toBe(true)

      // 结束之前已在途的一次取数（轮次信号触发，挂起不返回）。
      await wrapper.setProps({ refreshToken: 1 })
      await flushFake()
      expect(pendingIdle, '这一次 idle 取数挂起').toHaveLength(1)

      // 点结束：调度 1.5s 后的强刷。
      await wrapper.find('[data-testid="chat-open-row"] [data-testid="chat-row-end"]').trigger('click')
      await flushFake(2)
      expect(wrapper.find('[data-testid="chat-open-row"]').exists()).toBe(false)

      // 定时强刷发起（第二次 idle 取数），以服务端为准：这条已结束，返回空。
      await vi.advanceTimersByTimeAsync(1600)
      await flushFake(2)
      expect(pendingIdle).toHaveLength(2)
      pendingIdle[1]!([])
      await flushFake(3)

      // 迟到的旧取数返回：旧快照里这一行还是 idle，必须在序号检查处丢弃
      // （idle→ended 不发事件，旧快照落进缓存会把行永远卡在组里）。
      pendingIdle[0]!([idleRow])
      await flushFake(3)
      expect(wrapper.find('[data-testid="chat-open-row"]').exists(), '迟到的旧快照不得让行回到组里').toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('树里的结束按钮（票 60）', () => {
  it('运行中/等你确认的树行有结束键；空闲行没有', async () => {
    const treeRows = [
      summaryRow({ id: 'running', state: 'running', display_name: '树运行中' }),
      summaryRow({ id: 'waiting', state: 'waiting', display_name: '树等你确认' }),
      summaryRow({ id: 'idle', state: 'idle', display_name: '树空闲' }),
    ]
    stubListClaudeSessions(treeRows, treeRows)
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const byId = new Map(
      wrapper.findAll('[data-testid="chat-row"]').map((rowEl) => [rowEl.attributes('data-session-id'), rowEl]),
    )
    expect(byId.get('running')!.find('[data-testid="chat-row-stop"]').exists(), '运行中行有停止这一轮').toBe(true)
    expect(byId.get('running')!.find('[data-testid="chat-row-end"]').exists(), '运行中行有结束').toBe(true)
    expect(byId.get('waiting')!.find('[data-testid="chat-row-end"]').exists(), '等你确认行有结束').toBe(true)
    expect(byId.get('idle')!.find('[data-testid="chat-row-stop"]').exists()).toBe(false)
    expect(byId.get('idle')!.find('[data-testid="chat-row-end"]').exists(), '空闲的树行不加按钮').toBe(false)
  })

  it('仅电脑行（可续开扫描带回）没有结束与停止键', async () => {
    listResumableSessions.mockResolvedValue(pageOf([resumableRow({ session_id: 'uuid-only-computer' })]))
    stubListClaudeSessions([], [summaryRow()])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const computer = wrapper.find('[data-testid="chat-row"][data-session-id="uuid-only-computer"]')
    expect(computer.exists()).toBe(true)
    expect(computer.find('[data-testid="chat-row-end"]').exists()).toBe(false)
    expect(computer.find('[data-testid="chat-row-stop"]').exists()).toBe(false)
  })

  it('树里的结束键调用 stopSession（按行 ID 结束进程）', async () => {
    const treeRows = [summaryRow({ id: 'tree-running', state: 'running', display_name: '树运行中' })]
    stubListClaudeSessions(treeRows, treeRows)
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const row = wrapper.find('[data-testid="chat-row"][data-session-id="tree-running"]')
    await row.find('[data-testid="chat-row-end"]').trigger('click')
    await flush()
    expect(stopSession).toHaveBeenCalledWith('tree-running')
  })
})
