// 侧栏行解剖与树观感用例（票 55，spec 决策 65）：从 ChatSidebar.spec 拆出
// 的观感契约——平面行的行解剖（运行中圆点 + 停止图标、同名才显示短标识、
// 未命名兜底、结束行不再变淡）、文件夹行的内联图标与旋转箭头、树缩进的
// 引导线分支、骨架屏与“图标 + 一句话 + 一个按钮”的空态、底部加载更多。
// 端点在测试里全部 mock（挂载方式与 ChatSidebar.spec 同一套替身）。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ChatSidebar from '@/components/ChatSidebar.vue'
import ChatFolderNode from '@/components/ChatFolderNode.vue'
import ChatSidebarRow from '@/components/ChatSidebarRow.vue'
import type { SidebarRowView, TreeSection } from '@/components/chatSidebarModel'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { mountWithApp } from '@/test-utils/mount'
import type { AgentFolder, AgentProxy, ResumablePage, ResumableSession, SessionSummary } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

const showToastMock = vi.hoisted(() => vi.fn())

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock }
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
const listAgentDirs = vi.mocked(endpoints.listAgentDirs)
const createAgentSession = vi.mocked(endpoints.createAgentSession)
const resumeAgentSession = vi.mocked(endpoints.resumeAgentSession)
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
    // 票 52：聊天页签按助手归属（token_name 对助手名）过滤；缺省对齐
    // 默认助手“工作机”。
    token_name: '工作机',
    ...overrides,
  }
  // 票 55：侧栏行标题 = 标题 → 首句话 → 未命名对话；fixture 的标题从
  // display_name 取（服务器上 display_name 本就是标题优先的展示名）。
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

function pageOf(items: ResumableSession[], total = items.length, offset = 0): ResumablePage {
  return { items, total, offset, limit: 50 }
}

// mountSidebar 缺省落在第二层（agentID=ag-1）：观感用例都钉在“进入某个
// 助手之后”。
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
  pushMock.mockReset()
  showToastMock.mockReset()
  listAgentProxies.mockReset()
  listClaudeSessions.mockReset()
  listAgentFolders.mockReset()
  listResumableSessions.mockReset()
  listAgentDirs.mockReset()
  createAgentSession.mockReset()
  resumeAgentSession.mockReset()
  interruptSession.mockReset()
  stopAllAgentSessions.mockReset()

  listAgentProxies.mockResolvedValue([proxyRow()])
  listClaudeSessions.mockResolvedValue([sessionRow()])
  listAgentFolders.mockResolvedValue([])
  listResumableSessions.mockResolvedValue(pageOf([]))
  listAgentDirs.mockResolvedValue({ items: [], total: 0, offset: 0, limit: 50 })
  createAgentSession.mockResolvedValue({ claude_session_id: 'cs-new' })
  resumeAgentSession.mockResolvedValue({ claude_session_id: 'cs-res' })
  interruptSession.mockResolvedValue(undefined)
  stopAllAgentSessions.mockResolvedValue({ stopped: 1 })
})

describe('会话行解剖与树观感（票 55）', () => {
  // 行解剖：运行中的行带跳动圆点与停止图标按钮；已结束的行不再整体变淡。
  it('运行中行有圆点与停止图标，结束行不再变淡', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'run', state: 'running', display_name: '运行中', short_key: 'aaaa' }),
      sessionRow({ id: 'done', state: 'ended', display_name: '已结束', short_key: 'bbbb' }),
    ])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const running = rowOf(wrapper, '运行中')
    expect(running.attributes('data-running')).toBe('true')
    expect(running.find('[data-testid="chat-row-dot"]').exists(), '跳动小圆点').toBe(true)
    expect(running.find('[data-testid="chat-row-stop"]').exists(), '停止图标按钮不藏菜单').toBe(true)
    expect(running.find('[data-testid="chat-row-stop"]').find('svg').exists()).toBe(true)

    const ended = rowOf(wrapper, '已结束')
    expect(ended.attributes('data-running')).toBe('false')
    expect(ended.find('[data-testid="chat-row-dot"]').exists()).toBe(false)
    expect(ended.classes(), '已结束的行不再整体变淡').not.toContain('chat-row--ended')
  })

  // 票 55 审查 ④：waiting（等你确认）也是活跃——圆点用警示色，不是静默行。
  it('waiting 行带警示色圆点与停止图标', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'w', state: 'waiting', display_name: '等你确认', short_key: 'aaaa' }),
    ])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const row = rowOf(wrapper, '等你确认')
    expect(row.attributes('data-running'), 'waiting 是活跃行').toBe('true')
    const dot = row.find('[data-testid="chat-row-dot"]')
    expect(dot.exists()).toBe(true)
    expect(dot.classes()).toContain('chat-row__dot--waiting')
    expect(row.find('[data-testid="chat-row-stop"]').exists(), 'waiting 可停止').toBe(true)
  })

  // 票 55：行内不再有状态词（chat-row-state 退场），第二行只留时间。
  it('行内只有标题、短标识（同名时）、时间与停止图标', async () => {
    listClaudeSessions.mockResolvedValue([sessionRow({ state: 'idle' })])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const row = rowOf(wrapper, 'hermes')
    expect(row.find('[data-testid="chat-row-state"]').exists(), '状态词退场').toBe(false)
    expect(row.find('[data-testid="chat-row-time"]').exists()).toBe(true)
    expect(row.find('[data-testid="chat-row-key"]').exists(), '标题唯一时不显示短标识').toBe(false)
    expect(row.find('[data-testid="chat-row-pending"]').exists(), '待处理数退场').toBe(false)
  })

  // 票 55：短标识只在同名会话旁显示。
  it('同名会话都显示短标识，标题唯一的不显示', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'a', display_name: '同一个名字', short_key: 'aaaa' }),
      sessionRow({ id: 'b', display_name: '同一个名字', short_key: 'bbbb' }),
      sessionRow({ id: 'c', display_name: '独一无二', short_key: 'cccc' }),
    ])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const rows = wrapper.findAll('[data-testid="chat-row"]')
    const dupes = rows.filter((row) => row.find('[data-testid="chat-row-name"]').text() === '同一个名字')
    expect(dupes).toHaveLength(2)
    for (const row of dupes) expect(row.find('[data-testid="chat-row-key"]').exists(), '同名行显示短标识').toBe(true)
    expect(rowOf(wrapper, '独一无二').find('[data-testid="chat-row-key"]').exists()).toBe(false)
  })

  // 票 55：标题退路——没有标题也没有首句话的行叫“未命名对话”（不带短标识）。
  it('没有标题与摘要的行标题是“未命名对话”', async () => {
    listClaudeSessions.mockResolvedValue([sessionRow({ display_name: '' })])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    expect(rowOf(wrapper, '未命名对话').exists()).toBe(true)
  })

  // 票 55 修订：无自有会话、恰好一个子目录的过路文件夹并成一行——链尾
  // 真实路径作行身份，标签 'subtree / deep'；展开链尾取数与渲染照常。
  it('过路文件夹链并成一行（标签 a / b），展开链尾照常取数渲染', async () => {
    listClaudeSessions.mockResolvedValue([])
    listAgentFolders.mockResolvedValue([
      { folder: '/x/hermes', count: 1 },
      { folder: '/x/hermes/subtree', count: 0 },
      { folder: '/x/hermes/subtree/deep', count: 2 },
    ] satisfies AgentFolder[])
    listResumableSessions.mockImplementation(async (_agentId: string, folder: string) => {
      if (folder === '/x/hermes/subtree/deep') {
        return pageOf([resumableRow({ session_id: 'uuid-deep', summary: '深处的旧对话', folder: '/x/hermes/subtree/deep' })], 1)
      }
      return pageOf([], 0)
    })
    const wrapper = mountSidebar()
    await flush()
    expect(wrapper.findAll('[data-testid="chat-folder"]').map((node) => node.attributes('data-folder'))).toEqual([
      '/x/hermes',
    ])

    // 中段的 subtree 不再单独成行：一条合并行，键 = 链尾真实路径。
    await expandFolder(wrapper, '/x/hermes')
    expect(folderOf(wrapper, '/x/hermes').findAll('[data-testid="chat-folder"]').map((node) => node.attributes('data-folder'))).toEqual([
      '/x/hermes/subtree/deep',
    ])
    const merged = folderOf(wrapper, '/x/hermes/subtree/deep')
    expect(merged.find('[data-testid="chat-folder-label"]').text()).toBe('subtree / deep')
    expect(merged.attributes('data-expanded')).toBe('false')

    // 合并行作为一个单元展开：取数与渲染都落在链尾。
    await expandFolder(wrapper, '/x/hermes/subtree/deep')
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/x/hermes/subtree/deep', { offset: 0, limit: 50, subtree: false })
    expect(folderOf(wrapper, '/x/hermes/subtree/deep').attributes('data-expanded')).toBe('true')
    expect(rowOf(wrapper, '深处的旧对话').exists(), '链尾的会话行渲染出来').toBe(true)
  })

  // 票 55 修订：有自己的会话（索引计数 > 0）的文件夹绝不合并——并进链尾
  // 会把它们藏掉；恰好一个子目录也不折。
  it('有自己的会话的文件夹不合并（即使恰好一个子目录）', async () => {
    listClaudeSessions.mockResolvedValue([])
    listAgentFolders.mockResolvedValue([
      { folder: '/x/hermes', count: 1 },
      { folder: '/x/hermes/own', count: 3 },
      { folder: '/x/hermes/own/leaf', count: 0 },
    ] satisfies AgentFolder[])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    await expandFolder(wrapper, '/x/hermes/own')
    expect(wrapper.findAll('[data-testid="chat-folder"]').map((node) => node.attributes('data-folder'))).toEqual([
      '/x/hermes',
      '/x/hermes/own',
      '/x/hermes/own/leaf',
    ])
  })

  // 票 55 修订：真实数据里索引只上报有自有会话的目录（过路目录没有节点），
  // 嵌套目录会直接成为根——行标签必须补回被省略的祖先段，否则只剩末段。
  it('索引只含有会话的嵌套目录时，行标签补回被省略的祖先段', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'only', cwd: '/x/hermes/chain/only', display_name: '链尾' }),
      sessionRow({ id: 'down', cwd: '/x/hermes/subtree/deep/down', display_name: '深处' }),
    ])
    listAgentFolders.mockResolvedValue([
      { folder: '/x/hermes/chain/only', count: 1 },
      { folder: '/x/hermes/subtree/deep/down', count: 1 },
    ] satisfies AgentFolder[])
    const wrapper = mountSidebar()
    await flush()
    const labels = wrapper.findAll('[data-testid="chat-folder"]').map((node) => [
      node.attributes('data-folder'),
      node.find('[data-testid="chat-folder-label"]').text(),
    ])
    expect(labels).toEqual([
      ['/x/hermes/chain/only', 'chain / only'],
      ['/x/hermes/subtree/deep/down', 'subtree / deep / down'],
    ])
  })

  // 票 55 修订：文件夹名可换行到两行（手机没有悬停提示，行尾要看得见）；
  // 会话行标题仍单行省略（title 提示保留）。
  it('文件夹行带两行截断标记，会话行标题保持单行类与 title', () => {
    const longLabel = '一个特别长的文件夹名称需要在两行内截断也要保住行尾可读继续写到超出一行为止'
    const node = (path: string, label: string): TreeSection['node'] => ({ path, label, count: 1, children: [] })
    const section: TreeSection = {
      key: `/x/${longLabel}`,
      node: node(`/x/${longLabel}`, longLabel),
      depth: 0,
      expanded: false,
      expandable: true,
      badge: 1,
      rows: [],
      loading: false,
      loaded: true,
      hasMore: false,
      children: [],
    }
    const tree = mountWithApp(ChatFolderNode, {
      props: { section, currentId: '', stoppingIds: new Set<string>() },
    })
    const label = tree.find('[data-testid="chat-folder-label"]')
    expect(label.attributes('data-clamp'), '文件夹名的两行截断标记').toBe('2')

    const row: SidebarRowView = {
      key: 'r1',
      kind: 'known',
      id: 's1',
      title: '很长的对话标题仍然完整',
      summary: '',
      shortKey: '',
      showKey: false,
      state: 'idle',
      active: false,
      remote: true,
      onlyComputer: false,
      onComputer: false,
      cancellable: false,
      time: '12-12 12:00',
      timeTitle: '',
      known: null,
      resumable: null,
    }
    const rowWrapper = mountWithApp(ChatSidebarRow, {
      props: { row, current: false, stopping: false, depth: 3 },
    })
    const name = rowWrapper.find('[data-testid="chat-row-name"]')
    expect(name.classes(), '会话标题仍是单行类').toContain('chat-row__title')
    expect(name.attributes('title')).toBe('很长的对话标题仍然完整')
    expect(name.attributes('data-clamp'), '会话标题没有两行截断标记').toBeUndefined()
  })

  // 票 55：展开层 = 一条淡竖引导线包住的分支，先会话行、后子文件夹段；
  // 缩进由嵌套的 branch 累积（28→44→56 封顶，见样式契约）。
  it('展开层先会话后子文件夹，子文件夹嵌在上一层的分支里', async () => {
    listAgentFolders.mockResolvedValue([
      { folder: '/x/hermes', count: 1 },
      { folder: '/x/hermes/sub', count: 1 },
    ])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const parent = folderOf(wrapper, '/x/hermes')
    const branch = parent.find('[data-testid="chat-folder-rows"]')
    expect(branch.exists(), '展开层是分支容器（带引导线）').toBe(true)
    expect(branch.classes()).toContain('chat-folder__branch')
    // 子文件夹段在父级的分支里（缩进一层的容器承载）。
    const child = branch.find('[data-testid="chat-folder"][data-folder="/x/hermes/sub"]')
    expect(child.exists(), '子文件夹嵌在父级分支里').toBe(true)
    // 展开子文件夹：它自己的分支在它的段内。
    await child.find('[data-testid="chat-folder-head"]').trigger('click')
    await flush()
    expect(child.find('[data-testid="chat-folder-rows"]').exists()).toBe(true)
  })

  // 票 55：文件夹行 = 旋转箭头 + 文件夹图标 + 名称 + 灰色会话数。
  it('文件夹行带内联文件夹图标与箭头，展开时箭头转 90°', async () => {
    const wrapper = mountSidebar()
    await flush()
    const head = folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-head"]')
    expect(head.find('[data-testid="chat-folder-arrow"]').exists(), '展开箭头').toBe(true)
    expect(head.find('.chat-folder__icon').exists(), '内联文件夹图标').toBe(true)
    expect(folderOf(wrapper, '/x/hermes').find('.chat-folder__chev--open').exists()).toBe(false)

    await expandFolder(wrapper, '/x/hermes')
    expect(folderOf(wrapper, '/x/hermes').find('.chat-folder__chev--open').exists(), '展开后箭头旋转').toBe(true)
  })

  // 票 55：加载用骨架屏，不再转圈。
  it('首页加载中给骨架屏（不出现 loading 转圈）', async () => {
    listClaudeSessions.mockReturnValue(new Promise<never>(() => {}))
    const wrapper = mountSidebar()
    await flush()
    expect(wrapper.find('[data-testid="chat-tree-loading"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-tree"]').classes()).toContain('chat-tree')
    expect(wrapper.find('.van-loading').exists(), '侧栏不再用转圈').toBe(false)
  })

  // 票 55：空态 = 图标 + 一句话 + “新对话”按钮。
  it('这台电脑还没有对话：空态给一句话与“新对话”按钮', async () => {
    listClaudeSessions.mockResolvedValue([])
    listAgentFolders.mockResolvedValue([])
    const wrapper = mountSidebar()
    await flush()
    const empty = wrapper.find('[data-testid="chat-list-empty"]')
    expect(empty.exists()).toBe(true)
    expect(empty.text()).toContain('还没有对话')
    expect(empty.find('[data-testid="chat-empty-new"]').exists()).toBe(true)
    await empty.find('[data-testid="chat-empty-new"]').trigger('click')
    expect(wrapper.find('[data-testid="chat-new-panel"]').exists(), '按钮打开新建面板').toBe(true)
  })

  // 票 55 审查 ⑩：本机页签的空态不出现“新对话”（那是远程新建面板），
  // 文案换成“本机对话”的说法。
  it('本机页签空态：本机文案，不给“新对话”按钮', async () => {
    listClaudeSessions.mockResolvedValue([])
    listAgentFolders.mockResolvedValue([])
    const wrapper = mountSidebar()
    await flush()
    await wrapper.find('[data-testid="chat-tab-local"]').trigger('click')
    await flush()
    const empty = wrapper.find('[data-testid="chat-list-empty"]')
    expect(empty.exists()).toBe(true)
    expect(empty.text()).toContain('本机')
    expect(empty.find('[data-testid="chat-empty-new"]').exists(), '本机页签不给新建远程入口').toBe(false)
  })

  // 票 55 修复：层级下传——递归的文件段每层 +1（根 0），行拿到自己的
  // 层级；三层及以深的行加 chat-row--deep（次要元信息让位给标题）。
  it('树层级下传：嵌套文件段与行都带 depth，深层行让元信息让位', () => {
    const node = (path: string): TreeSection['node'] => ({
      path,
      label: path.split('/').pop() ?? path,
      count: 1,
      children: [],
    })
    const section = (path: string, children: TreeSection[] = []): TreeSection => ({
      key: path,
      node: node(path),
      depth: 0,
      expanded: true,
      expandable: true,
      badge: 1,
      rows: [],
      loading: false,
      loaded: true,
      hasMore: false,
      children,
    })
    const nested = section('/x', [section('/x/a', [section('/x/a/b', [section('/x/a/b/c')])])])
    const tree = mountWithApp(ChatFolderNode, {
      props: { section: nested, currentId: '', stoppingIds: new Set<string>() },
    })
    expect(tree.findAll('[data-testid="chat-folder"]').map((n) => n.attributes('data-depth'))).toEqual([
      '0',
      '1',
      '2',
      '3',
    ])

    const row: SidebarRowView = {
      key: 'r1',
      kind: 'known',
      id: 's1',
      title: '很长的对话标题仍然完整',
      summary: '',
      shortKey: '',
      showKey: false,
      state: 'idle',
      active: false,
      remote: true,
      onlyComputer: false,
      onComputer: false,
      cancellable: false,
      time: '12-12 12:00',
      timeTitle: '',
      known: null,
      resumable: null,
    }
    const deep = mountWithApp(ChatSidebarRow, {
      props: { row, current: false, stopping: false, depth: 3 },
    })
    expect(deep.attributes('data-depth')).toBe('3')
    expect(deep.classes()).toContain('chat-row--deep')
    expect(deep.find('[data-testid="chat-row-name"]').attributes('title')).toBe('很长的对话标题仍然完整')

    const shallow = mountWithApp(ChatSidebarRow, {
      props: { row, current: false, stopping: false, depth: 2 },
    })
    expect(shallow.classes()).not.toContain('chat-row--deep')
  })

  // 票 55：底部“加载更多”显式一行（滚动到底也会自动续页）。
  it('还有余量时给“加载更多”行（按钮文案不是“正在加载”）', async () => {
    listClaudeSessions.mockResolvedValue([])
    listAgentFolders.mockResolvedValue([{ folder: '/x/hermes', count: 61 }])
    listResumableSessions.mockResolvedValue(pageOf(Array.from({ length: 50 }, (_, i) => resumableRow({ session_id: `uuid-${i}`, summary: `旧对话 ${i}` })), 61, 0))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    const more = folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-more"]')
    expect(more.exists()).toBe(true)
    expect(more.text()).toBe('加载更多')
  })
})
