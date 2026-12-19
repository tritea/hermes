// 聊天式侧栏用例（remote-agent 票 45，spec 决策 51）：按文件夹成树、懒加载
// （折叠不发请求、展开取第一页、滚动到底取下一页并在 total 处停）、两个
// 页签互不混入、点击行为（已知行直接进入；只在电脑上/电脑上还有副本才弹
// 面板，动作只给适用的）、行级停止失败 toast 服务端文案、小缓存（TTL 内
// 二次展开不重拉）、全屏按钮的环境判定、新对话入口与助手引导。
//
// 契约（给实现者的 testid 清单见文件末尾注释与报告）。端点在测试里全部
// mock；宽窄与全屏能力用替身驱动。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ChatSidebar from '@/components/ChatSidebar.vue'
import ChatAgentList from '@/components/ChatAgentList.vue'
import { resetChatSidebarCache } from '@/components/chatSidebarCache'
import { mountWithApp } from '@/test-utils/mount'
import { ApiError } from '@/api/client'
import type { AgentFolder, AgentProxy, ResumablePage, ResumableSession, SessionSummary } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

const showToastMock = vi.hoisted(() => vi.fn())
const showConfirmDialogMock = vi.hoisted(() => vi.fn())

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock, showConfirmDialog: showConfirmDialogMock }
})

// 票 58：签名判定用真实实现，只截获 commandAuth 检查续开载荷。
const commandAuthMock = vi.hoisted(() => vi.fn(() => Promise.resolve(undefined)))
vi.mock('@/security/sessionSigning', async () => {
  const actual = await vi.importActual<typeof import('@/security/sessionSigning')>('@/security/sessionSigning')
  return { ...actual, commandAuth: commandAuthMock }
})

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
  // 票 55：侧栏行标题 = 标题 → 首句话 → 未命名对话。fixture 的标题从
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

// mountSidebar 缺省落在第二层（agentID=ag-1）：树/动作的用例都钉在
// “进入某个助手之后”；第一层用例显式传 agentID=''（票 52 修订）。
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

async function switchTab(wrapper: VueWrapper, tab: 'chat' | 'local'): Promise<void> {
  await wrapper.find(`[data-testid="chat-tab-${tab}"]`).trigger('click')
  await flush()
}

function toastTexts(): string[] {
  return Array.from(document.querySelectorAll('.van-toast')).map((node) => node.textContent ?? '')
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  // 模块级小缓存跨用例共享：每条用例从干净缓存开始（TTL 用例自己验证）。
  resetChatSidebarCache()
  pushMock.mockReset()
  showToastMock.mockReset()
  showConfirmDialogMock.mockReset()
  commandAuthMock.mockReset()
  commandAuthMock.mockResolvedValue(undefined)
  showConfirmDialogMock.mockResolvedValue('confirm')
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

afterEach(() => {
  vi.unstubAllGlobals()
  delete (document as unknown as Record<string, unknown>).fullscreenEnabled
})

describe('聊天侧栏：树与页签（票 45 ①④）', () => {
  it('聊天页签：目录 = 已知会话的目录 ∪ 文件夹索引，按路径排序；徽标以展开后的服务端总数为准', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 's1', cwd: '/x/hermes' }),
      sessionRow({ id: 's2', cwd: '/x/blog' }),
      sessionRow({ id: 'h1', cwd: '/home/me', source: 'hook', session_key: 'hook-key' }),
    ])
    listAgentFolders.mockResolvedValue([
      { folder: '/x/hermes', count: 4 },
      { folder: '/y/only', count: 2 },
    ] satisfies AgentFolder[])
    listResumableSessions.mockResolvedValue(pageOf([], 4))
    const wrapper = mountSidebar()
    await flush()

    const folders = wrapper.findAll('[data-testid="chat-folder"]').map((node) => node.attributes('data-folder'))
    expect(folders).toEqual(['/x/blog', '/x/hermes', '/y/only'])
    // 评审：首屏加载前不摆一个可能和展开结果打架的数字（索引数的是电脑上
    // 全部记录，聊天页签只渲染远程行）。
    expect(folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-count"]').exists()).toBe(false)
    expect(folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-label"]').attributes('title')).toBe('/x/hermes')

    await expandFolder(wrapper, '/x/hermes')
    expect(folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-count"]').text(), '展开后取服务端 total').toBe('4')
  })

  it('本机对话页签只有 hook 会话的目录，两个页签互不混入', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 's1', cwd: '/x/hermes' }),
      sessionRow({ id: 'h1', cwd: '/home/me', source: 'hook', session_key: 'hook-key', display_name: '本地任务' }),
    ])
    const wrapper = mountSidebar()
    await flush()
    expect(wrapper.findAll('[data-testid="chat-folder"]').map((node) => node.attributes('data-folder'))).toContain('/x/hermes')

    await switchTab(wrapper, 'local')
    expect(wrapper.findAll('[data-testid="chat-folder"]').map((node) => node.attributes('data-folder'))).toEqual(['/home/me'])
    // 本机页签的行就是全量已知行：徽标直接给行数（不会与服务端分页打架）。
    expect(folderOf(wrapper, '/home/me').find('[data-testid="chat-folder-count"]').text()).toBe('1')
    await expandFolder(wrapper, '/home/me')
    expect(rowOf(wrapper, '本地任务').exists()).toBe(true)
    expect(wrapper.findAll('[data-testid="chat-row"]').some((row) => row.text().includes('hermes'))).toBe(false)
    // 本机对话页签不取远程助手的电脑记录。
    expect(listResumableSessions).not.toHaveBeenCalled()
  })

  // 票 48 A：本机对话的行点开进入只读详情（侧栏只负责导航；只读形态由
  // 详情页按 source 决定）。
  it('本机对话页签：点 hook 行直接进入详情，不弹动作面板', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'hook-1', cwd: '/x/hermes', source: 'hook', session_key: 'hook-key', display_name: '本地任务' }),
    ])
    const wrapper = mountSidebar()
    await flush()
    await switchTab(wrapper, 'local')
    await expandFolder(wrapper, '/x/hermes')
    await rowOf(wrapper, '本地任务').trigger('click')
    await flush()

    expect(wrapper.find('[data-testid="chat-action-panel"]').exists()).toBe(false)
    expect(wrapper.emitted('open')?.[0]).toEqual(['hook-1'])
  })
})

describe('懒加载与分页（票 45 ②③）', () => {
  it('文件夹默认折叠不发请求；展开才按目录分页取（offset=0、limit=50、subtree=false）', async () => {
    listResumableSessions.mockResolvedValue(pageOf([resumableRow({ session_id: 'uuid-1', summary: '电脑上的旧对话' })]))
    const wrapper = mountSidebar()
    await flush()
    expect(listResumableSessions, '折叠时一个请求都不发').not.toHaveBeenCalled()

    await expandFolder(wrapper, '/x/hermes')
    expect(folderOf(wrapper, '/x/hermes').attributes('data-expanded')).toBe('true')
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/x/hermes', { offset: 0, limit: 50, subtree: false })
    expect(folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-rows"]').exists()).toBe(true)
    expect(rowOf(wrapper, '电脑上的旧对话').attributes('data-kind')).toBe('computer')
  })

  it('滚动到底取下一页，offset + 返回条数 >= total 后停止', async () => {
    // 目录从索引来（没有已知会话行，66 行全是电脑上的记录，便于数页）。
    listClaudeSessions.mockResolvedValue([])
    listAgentFolders.mockResolvedValue([{ folder: '/x/hermes', count: 61 }])
    const first = Array.from({ length: 50 }, (_, i) => resumableRow({ session_id: `uuid-${i}`, summary: `旧对话 ${i}` }))
    listResumableSessions
      .mockResolvedValueOnce(pageOf(first, 61, 0))
      .mockResolvedValueOnce(pageOf(Array.from({ length: 11 }, (_, i) => resumableRow({ session_id: `uuid-last-${i}`, summary: `末页 ${i}` })), 61, 50))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    // 评审：只有一个滚动容器（整棵树）——文件夹内部不再套一层滚动，
    // 手机上滑到文件夹底部才能继续往下翻。
    const tree = wrapper.find('[data-testid="chat-tree"]')
    expect(folderOf(wrapper, '/x/hermes').find('[data-testid="chat-folder-rows"]').exists()).toBe(true)
    const el = tree.element as HTMLElement
    Object.defineProperty(el, 'scrollHeight', { value: 1000, configurable: true })
    Object.defineProperty(el, 'clientHeight', { value: 400, configurable: true })
    el.scrollTop = 600 // 已到底
    await tree.trigger('scroll')
    await flush()
    expect(listResumableSessions).toHaveBeenLastCalledWith('ag-1', '/x/hermes', { offset: 50, limit: 50, subtree: false })
    expect(folderOf(wrapper, '/x/hermes').findAll('[data-testid="chat-row"]').length).toBe(61)

    // 已到 total：再滚也不再请求。
    await tree.trigger('scroll')
    await flush()
    expect(listResumableSessions).toHaveBeenCalledTimes(2)
  })

  it('TTL 内再次展开不重拉（小缓存）；切到别的目录各自请求', async () => {
    listAgentFolders.mockResolvedValue([{ folder: '/y/blog', count: 1 }])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    expect(listResumableSessions).toHaveBeenCalledTimes(1)

    await expandFolder(wrapper, '/x/hermes') // 折叠
    await expandFolder(wrapper, '/x/hermes') // 再展开
    expect(listResumableSessions, '缓存命中，不重拉').toHaveBeenCalledTimes(1)

    // 另一个目录（先在树里加出来：/y/blog 来自索引）
    await expandFolder(wrapper, '/y/blog')
    expect(listResumableSessions).toHaveBeenCalledTimes(2)
  })
})

describe('动作面板（票 45 ⑤⑨）', () => {
  it('同键去重：已知行与电脑记录只显示一条，且不标“仅电脑”', async () => {
    listClaudeSessions.mockResolvedValue([sessionRow({ id: 'sess-a', session_key: 'same-key', display_name: '同一个对话' })])
    listResumableSessions.mockResolvedValue(pageOf([resumableRow({ session_id: 'same-key', summary: '电脑上的同一对话' })]))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const rows = folderOf(wrapper, '/x/hermes').findAll('[data-testid="chat-row"]')
    expect(rows).toHaveLength(1)
    expect(rows[0]!.text()).toContain('同一个对话')
    expect(rows[0]!.find('[data-testid="chat-row-computer"]').exists(), '同键行不标仅电脑').toBe(false)
  })

  // 评审：已知行的唯一动作就是“继续”，直接进入对话——一个只有一个选项
  // 的底部面板在最高频路径上是纯摩擦。
  it('已知行（电脑上没有副本）：直接进入对话，不弹面板', async () => {
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    await rowOf(wrapper, 'hermes').trigger('click')
    await flush()

    expect(wrapper.find('[data-testid="chat-action-panel"]').exists()).toBe(false)
    expect(wrapper.emitted('open')?.[0]).toEqual(['sess-a'])
  })

  it('已知行 + 电脑上有同键副本：面板给“继续对话”与“复制一份”', async () => {
    listClaudeSessions.mockResolvedValue([sessionRow({ id: 'sess-a', session_key: 'same-key', display_name: '同一个对话' })])
    listResumableSessions.mockResolvedValue(pageOf([resumableRow({ session_id: 'same-key', summary: '电脑上的同一对话' })]))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    await rowOf(wrapper, '同一个对话').trigger('click')
    await flush()

    const panel = wrapper.find('[data-testid="chat-action-panel"]')
    expect(panel.exists()).toBe(true)
    expect(panel.find('[data-testid="chat-action-continue"]').exists()).toBe(true)
    expect(panel.find('[data-testid="chat-action-fork"]').exists()).toBe(true)
    expect(panel.find('[data-testid="chat-action-takeover"]').exists(), '已知行不需要接管').toBe(false)
  })

  it('已知行带 model/effort：续开请求体与签名载荷都带上；仅电脑行不带', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'sess-a', session_key: 'same-key', display_name: '同一个对话', model: 'opus', effort: 'low' }),
    ])
    listResumableSessions.mockResolvedValue(pageOf([resumableRow({ session_id: 'same-key', summary: '电脑上的同一对话' })]))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    await rowOf(wrapper, '同一个对话').trigger('click')
    await flush()

    await wrapper.find('[data-testid="chat-action-fork"]').trigger('click')
    await flush()

    expect(commandAuthMock).toHaveBeenLastCalledWith(expect.anything(), 'session.resume', {
      cwd: '/x/hermes',
      fork: true,
      session_id: 'same-key',
      model: 'opus',
      effort: 'low',
    })
    expect(resumeAgentSession).toHaveBeenLastCalledWith({
      agent_id: 'ag-1',
      session_id: 'same-key',
      fork: true,
      folder: '/x/hermes',
      model: 'opus',
      effort: 'low',
      auth: undefined,
    })
  })

  it('仅电脑行：面板给“接管”与“复制一份”，复制按 fork 调对接口并进入新行', async () => {
    listResumableSessions.mockResolvedValue(pageOf([resumableRow({ session_id: 'uuid-only', summary: '只在电脑上', interactive: false })]))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')
    await rowOf(wrapper, '只在电脑上').trigger('click')
    await flush()

    const panel = wrapper.find('[data-testid="chat-action-panel"]')
    expect(panel.find('[data-testid="chat-action-continue"]').exists()).toBe(false)
    expect(panel.find('[data-testid="chat-action-takeover"]').text()).toContain('接管')
    await panel.find('[data-testid="chat-action-fork"]').trigger('click')
    await flush()

    expect(resumeAgentSession).toHaveBeenCalledWith({
      agent_id: 'ag-1',
      session_id: 'uuid-only',
      fork: true,
      folder: '/x/hermes',
      auth: undefined,
    })
    expect(wrapper.emitted('open')?.[0]).toEqual(['cs-res'])
  })

  // 票 47：interactive 是“终端交互会话”（true=不是代理托管），不是“Hermes
  // 认得它”。电脑条目没有会话行 ID，两种取值都只能接管/复制，面板不给
  // “继续对话”。
  it('电脑行（interactive 两种取值）都标仅电脑，面板只给接管/复制', async () => {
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
      expect(row.find('[data-testid="chat-row-computer"]').exists(), `${marker} 标仅电脑`).toBe(true)
      await row.trigger('click')
      await flush()
      const panel = wrapper.find('[data-testid="chat-action-panel"]')
      expect(panel.find('[data-testid="chat-action-continue"]').exists(), `${marker} 不提供继续`).toBe(false)
      expect(panel.find('[data-testid="chat-action-takeover"]').exists(), `${marker} 提供接管`).toBe(true)
    }
  })

  // 票 47 兜底：服务端升级前扫描会把 hook 会话的 transcript 列进可续开；
  // 命中已加载 hook 会话键的电脑条目不得出现在聊天页签（本机页签照常）。
  it('聊天页签滤掉命中 hook 会话键的电脑条目；本机页签照常列出 hook 会话', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'sess-a', cwd: '/x/hermes' }),
      sessionRow({ id: 'hook-1', cwd: '/x/hermes', source: 'hook', session_key: 'hook-key', display_name: '本地任务' }),
    ])
    listResumableSessions.mockResolvedValue(
      pageOf([
        resumableRow({ session_id: 'hook-key', summary: 'hook 的旧记录' }),
        resumableRow({ session_id: 'uuid-ok', summary: '真正的旧对话' }),
      ]),
    )
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const chatText = wrapper.findAll('[data-testid="chat-row"]').map((row) => row.text())
    expect(chatText.some((text) => text.includes('真正的旧对话'))).toBe(true)
    expect(chatText.some((text) => text.includes('hook 的旧记录')), 'hook 的 transcript 不进聊天页签').toBe(false)
    expect(chatText.some((text) => text.includes('本地任务')), 'hook 会话行也不进聊天页签').toBe(false)

    // 页签切换保留展开状态：/x/hermes 在聊天页签已展开，切过来直接看到行。
    await switchTab(wrapper, 'local')
    const localText = wrapper.findAll('[data-testid="chat-row"]').map((row) => row.text())
    expect(localText.some((text) => text.includes('本地任务')), '本机页签照常列出 hook 会话').toBe(true)
  })

  it('接管：确认弹窗后才以 mode=takeover 调用；取消不发请求', async () => {
    listResumableSessions.mockResolvedValue(pageOf([resumableRow({ session_id: 'uuid-only', summary: '只在电脑上' })]))
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    showConfirmDialogMock.mockRejectedValueOnce(new Error('cancel'))
    await rowOf(wrapper, '只在电脑上').trigger('click')
    await flush()
    await wrapper.find('[data-testid="chat-action-takeover"]').trigger('click')
    await flush()
    expect(showConfirmDialogMock).toHaveBeenCalledTimes(1)
    expect(resumeAgentSession).not.toHaveBeenCalled()

    showConfirmDialogMock.mockResolvedValueOnce('confirm')
    await wrapper.find('[data-testid="chat-action-takeover"]').trigger('click')
    await flush()
    expect(resumeAgentSession).toHaveBeenLastCalledWith({
      agent_id: 'ag-1',
      session_id: 'uuid-only',
      folder: '/x/hermes',
      mode: 'takeover',
      auth: undefined,
    })
  })
})

describe('行级停止（票 45 ⑥）', () => {
  it('成功不提示；落定前再点不会重复中断（等状态变化才解除）', async () => {
    listClaudeSessions.mockResolvedValue([sessionRow({ id: 'sess-a', state: 'running', session_key: 'key-a' })])
    const wrapper = mountSidebar()
    await flush()
    await expandFolder(wrapper, '/x/hermes')

    const stop = () => rowOf(wrapper, 'hermes').find('[data-testid="chat-row-stop"]').trigger('click')
    await stop()
    await flush()
    expect(interruptSession).toHaveBeenCalledWith('sess-a')
    expect(showToastMock, '成功不提示').not.toHaveBeenCalled()
    // 票 55 审查 ⑫：成功落定后行保持 busy（状态尚未回流，按钮不可再点）。
    const stopButton = rowOf(wrapper, 'hermes').find('[data-testid="chat-row-stop"]')
    expect(stopButton.attributes('data-busy')).toBe('true')
    expect(stopButton.attributes('disabled')).toBeDefined()

    // 评审：行还显示“正在工作”（状态尚未回流），再点不能发第二次中断。
    await stop()
    await flush()
    expect(interruptSession).toHaveBeenCalledTimes(1)
  })

  it('失败 toast 服务端文案，且仍可重试', async () => {
    listClaudeSessions.mockResolvedValue([sessionRow({ id: 'sess-a', state: 'running', session_key: 'key-a' })])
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
  it('不支持全屏的环境也渲染按钮（票 61：不再隐藏）；支持时渲染并可切换', async () => {
    let wrapper = mountSidebar()
    await flush()
    // 票 61：环境不支持时按钮照样在——藏起来只会让人以为没有这个功能。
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

  // 票 52 修订 ① + 票 55：第一层列出全部助手（含离线）——名称、在线点、
  // 第二行“N 个对话 · M 个进行中”（离线写“离线”）；点进去才进树。
  it('第一层：助手列表含离线助手，行内要素齐全，点行进第二层', async () => {
    listAgentProxies.mockResolvedValue([
      proxyRow({ agent_id: 'ag-1', name: '工作机', folders: ['/x/hermes', '/y/blog'], running_sessions: 2 }),
      proxyRow({ agent_id: 'ag-2', name: '备用机', online: false, folders: ['/q/one'], running_sessions: 0 }),
    ])
    // “N 个对话”：按 token_name 对照助手名，来自已加载的列表首页。
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 's1', token_name: '工作机' }),
      sessionRow({ id: 's2', token_name: '工作机' }),
      sessionRow({ id: 's3', token_name: '备用机', display_name: 'B' }),
    ])
    const wrapper = mountSidebar('', '')
    await flush()

    const rows = wrapper.findAll('[data-testid="chat-agent-row"]')
    expect(rows).toHaveLength(2)
    const first = rows[0]!
    expect(first.find('[data-testid="chat-agent-name"]').text()).toBe('工作机')
    expect(first.find('[data-testid="chat-agent-dot"]').attributes('data-online')).toBe('true')
    expect(first.find('[data-testid="chat-agent-count"]').text()).toContain('2 个对话')
    expect(first.find('[data-testid="chat-agent-count"]').text()).toContain('2 个进行中')
    // 离线助手第二行写“离线”，不摆计数。
    expect(rows[1]!.find('[data-testid="chat-agent-dot"]').attributes('data-online'), '离线也列出').toBe('false')
    expect(rows[1]!.find('[data-testid="chat-agent-offline-row"]').text()).toBe('离线')
    expect(rows[1]!.find('[data-testid="chat-agent-count"]').exists()).toBe(false)
    // 第一层没有会话树，也不取文件夹索引。
    expect(wrapper.find('[data-testid="chat-tree"]').exists()).toBe(false)
    expect(listAgentFolders).not.toHaveBeenCalled()

    await first.trigger('click')
    expect(wrapper.emitted('selectAgent')?.[0]).toEqual(['ag-1'])
  })

  // 票 55：助手行是平面行，选中项浅色底（不再是描边卡片）。票 55 修订后
  // 两级钻取不会同时显示列表与树，选中态直接钉在列表组件上。
  it('选中的助手行带浅色底（平面行解剖）', async () => {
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

  // 票 52 修订 ⑧：单助手时第一层照常显示（不自动跳过）。
  it('单助手时第一层仍显示，不自动进入', async () => {
    const wrapper = mountSidebar('', '')
    await flush()
    expect(wrapper.findAll('[data-testid="chat-agent-row"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="chat-tree"]').exists()).toBe(false)
  })

  // 票 52 修订 ⑦：深链 agentID 直接落在第二层；返回行上抛 backAgents
  // （工作台据此去掉路由参数）。
  it('深链 agentID：直接进入该助手的树，返回行发出 backAgents', async () => {
    const wrapper = mountSidebar('', 'ag-1')
    await flush()
    expect(wrapper.find('[data-testid="chat-agent-list"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-agent-title"]').text()).toBe('工作机')
    expect(wrapper.find('[data-testid="chat-tree"]').exists()).toBe(true)

    await wrapper.find('[data-testid="chat-agent-back"]').trigger('click')
    expect(wrapper.emitted('backAgents')).toHaveLength(1)
  })

  // 票 55 修订 ⑨：宽屏也是两级钻取——树层不常驻助手列表，返回行把用户
  // 送回第一层（切助手要回列表，不再有并排三栏）。
  it('树层不常驻助手列表：返回回第一层', async () => {
    const wrapper = mountSidebar('', 'ag-1')
    await flush()
    expect(wrapper.find('[data-testid="chat-agent-list"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-agent-back"]').exists()).toBe(true)

    await wrapper.find('[data-testid="chat-agent-back"]').trigger('click')
    expect(wrapper.emitted('backAgents')).toHaveLength(1)
    expect(wrapper.emitted('selectAgent')).toBeUndefined()
  })

  // 票 52 修订 ③：两个助手各有同名文件夹——分别进入后行集合与节点数
  // 各是各的，分页也各取各的（缓存键带助手）。
  it('两个助手同名文件夹：进入不同助手看到不同的行与计数', async () => {
    listAgentProxies.mockResolvedValue([
      proxyRow({ agent_id: 'ag-1', name: '工作机', folders: ['/x/hermes'] }),
      proxyRow({ agent_id: 'ag-2', name: '备用机', folders: ['/x/hermes'] }),
    ])
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'sess-a', token_name: '工作机', display_name: 'A 的对话', cwd: '/x/hermes' }),
      sessionRow({ id: 'sess-b', token_name: '备用机', display_name: 'B 的对话', cwd: '/x/hermes' }),
    ])
    listAgentFolders.mockImplementation(async (agentId: string) => [
      { folder: '/x/hermes', count: agentId === 'ag-1' ? 3 : 5 },
    ])
    listResumableSessions.mockImplementation(async (agentId: string) =>
      pageOf([], agentId === 'ag-1' ? 3 : 5),
    )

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
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/x/hermes', { offset: 0, limit: 50, subtree: false })
    expect(listResumableSessions).toHaveBeenCalledWith('ag-2', '/x/hermes', { offset: 0, limit: 50, subtree: false })
  })

  // 票 52 ④：会话的 cwd 可能不在当前助手的允许文件夹里——展开它不得发
  // 请求（服务端会 409）、不得 toast，也不给展开箭头；只展示已知行。
  it('文件夹不在助手的允许范围：不发请求、不提示、不可展开，只渲染已知行', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'sess-out', cwd: '/outside/dir', display_name: '范围外的对话' }),
    ])
    listAgentFolders.mockResolvedValue([{ folder: '/x/hermes', count: 1 }])
    const wrapper = mountSidebar()
    await flush()

    const folder = folderOf(wrapper, '/outside/dir')
    expect(folder.exists(), '范围外目录来自会话 cwd，仍在树里').toBe(true)
    expect(folder.attributes('data-expandable')).toBe('false')
    expect(folder.find('[data-testid="chat-folder-arrow"]').exists(), '不给展开箭头').toBe(false)
    expect(rowOf(wrapper, '范围外的对话').exists(), '已知行照常显示').toBe(true)

    await folder.find('[data-testid="chat-folder-head"]').trigger('click')
    await flush()
    expect(listResumableSessions).not.toHaveBeenCalled()
    expect(showToastMock).not.toHaveBeenCalled()
  })

  // 票 52 ⑥：本机对话页签与所选助手无关（hook 会话没有助手归属）。
  it('本机对话页签的内容不随所选助手变化', async () => {
    listAgentProxies.mockResolvedValue([
      proxyRow({ agent_id: 'ag-1', name: '工作机' }),
      proxyRow({ agent_id: 'ag-2', name: '备用机' }),
    ])
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'hook-1', cwd: '/home/me', source: 'hook', session_key: 'hook-key', token_name: '', display_name: '本地任务' }),
    ])
    const wrapper = mountSidebar('', 'ag-2')
    await flush()
    await switchTab(wrapper, 'local')
    await expandFolder(wrapper, '/home/me')
    expect(rowOf(wrapper, '本地任务').exists()).toBe(true)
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
    listClaudeSessions.mockRejectedValueOnce(new ApiError(500, 'internal', '出了点问题'))
    const wrapper = mountSidebar()
    await flush(8)
    expect(wrapper.find('[data-testid="chat-list-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-folder"]').exists()).toBe(false)

    listClaudeSessions.mockResolvedValue([sessionRow()])
    await wrapper.find('[data-testid="chat-list-retry"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="chat-list-error"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-folder"]').exists()).toBe(true)
  })
})

describe('新对话与停止全部（票 45 能力保留）', () => {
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
    // 菜单收起时停止全部不在场（不再常驻占位）。
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(false)
    await wrapper.find('[data-testid="chat-agent-menu"]').trigger('click')
    await wrapper.find('[data-testid="chat-stop-all"]').trigger('click')
    await flush(8)
    expect(showConfirmDialogMock).toHaveBeenCalledTimes(1)
    expect(stopAllAgentSessions).toHaveBeenCalledTimes(1)
    expect(showToastMock.mock.calls.some((call) => String(call[0]).includes('已停止 1 个远程对话'))).toBe(true)
    // 动作完成后菜单收起。
    expect(wrapper.find('[data-testid="chat-stop-all"]').exists()).toBe(false)
  })
})

// 契约：data-testid
//   chat-side              侧栏根元素
//   chat-sidebar-title     标题（对话）
//   chat-fullscreen        全屏按钮（标题栏唯一一颗；环境不支持也渲染，点击给说明）
//   chat-refresh           刷新（代理、会话、文件夹索引）
//   chat-new-session       新对话
//   chat-tab-chat / chat-tab-local   页签
//   chat-agent-list        第一层：助手列表容器
//   chat-agent-row         第一层：助手行（data-agent-id）
//   chat-agent-name / chat-agent-folders / chat-agent-running   行内要素
//   chat-agent-dot         在线状态点（data-online）
//   chat-agent-header      第二层头部（返回 + 助手名）
//   chat-agent-back        第二层返回（上抛 backAgents）
//   chat-agent-title       第二层助手名
//   chat-stop-all          停止全部远程对话（第二层，在线助手）
//   chat-agent-guide / chat-agent-guide-access   无助手引导与接入码入口
//   chat-agent-offline     助手离线提示
//   chat-tree              树容器
//   chat-list-error / chat-list-retry  首页加载失败与重试
//   chat-list-empty        空态
//   chat-folder            文件夹节点（data-folder=完整路径，data-expanded）
//   chat-folder-head       文件夹头（点击展开/折叠）
//   chat-folder-label      末段（title=完整路径）
//   chat-folder-count      会话数
//   chat-folder-rows       展开后的行容器（滚动加载更多）
//   chat-folder-loading    正在加载更多
//   chat-row               会话行（data-kind=known|computer，data-session-id）
//   chat-row-name / chat-row-time / chat-row-state / chat-row-pending
//   chat-row-computer      “仅电脑”标记
//   chat-row-stop          行级停止
//   chat-action-panel      底部动作面板
//   chat-action-title / chat-action-summary
//   chat-action-continue / chat-action-takeover / chat-action-fork / chat-action-close
//   chat-new-panel         新对话面板
//   chat-new-root / chat-new-dir / chat-new-more   文件夹（根/子目录/更多）
//   chat-new-text / chat-new-submit / chat-new-cancel / chat-new-signing