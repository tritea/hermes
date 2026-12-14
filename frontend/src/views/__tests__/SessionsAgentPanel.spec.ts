// /sessions 页钻取式入口用例（remote-agent 票 17，spec 决策 26；前身票 05/12/16
// 的代理面板用例全部迁移到钻取层级，判定不弱化）：
//   L1 代理卡片（在线/离线、运行中数、白名单根数、末段预览）→ 点击进 L2
//   L2 白名单根目录行（末段 + 子树会话数客户端计数）→ 点击进 L3
//   L3 会话列表（可续开 + 该子树活跃代理会话）＋ 逐级返回导航
// 新建远程会话表单改为底部弹层（L2/L3 入口预填代理与根）；hook 会话留在
// L1“本机会话”分组区，不混进代理层级。
//
// 契约（给实现者的 testid 清单）：
//   [data-testid="agent-panel"]            钻取区根元素；代理接口不可用
//                                          （404/失败）或没有任何代理时整
//                                          个钻取区不渲染（降级模式随迁）
//   [data-testid="agent-refresh"]          手动刷新按钮（L1 头部，在线状态
//                                          暂不接事件）
//   [data-testid="agent-stop-all"]         停止全部远程对话按钮（票 23，L1
//                                          头部，确认弹窗后批量停止）
//   [data-testid="agent-proxy-row"]        L1 代理卡片（离线卡 disabled）
//   [data-testid="proxy-card-name"]        代理名（name 缺省回退 agent_id）
//   [data-testid="agent-proxy-state"]      在线状态徽标（在线/离线）
//   [data-testid="agent-proxy-sessions"]   运行中会话数（票 16 口径）
//   [data-testid="proxy-card-folder-count"]白名单根数
//   [data-testid="agent-proxy-folders"]    根目录末段预览（title=完整路径）
//   [data-testid="proxy-card-more"]        根目录预览溢出 +N
//   [data-testid="sessions-back"]          返回按钮（L2→L1、L3→L2）
//   [data-testid="sessions-crumb"]         面包屑（L2=代理名；L3=代理名 / 根末段）
//   [data-testid="folder-row"]             L2 根目录行（点击进 L3）
//   [data-testid="folder-row-name"]        根目录末段（title=完整路径）
//   [data-testid="folder-row-count"]       子树会话数（客户端计数）
//   [data-testid="agent-new-session"]      新建远程会话入口（L2 行内 + L3
//                                          头部），预填代理与根
//   [data-testid="agent-form-agent"]       代理下拉（仅 online 的代理，预填）
//   [data-testid="agent-form-folder"]      根目录下拉（预填）
//   [data-testid="agent-form-subdir"]      子目录下拉（票 12 随迁：首项
//                                          “（根目录本身）”值为空串）
//   [data-testid="agent-form-text"]        首条消息 textarea（必填）
//   [data-testid="agent-form-submit"]      创建按钮；代理/目录/消息缺一禁用
//   [data-testid="agent-form-cancel"]      收起弹层
//   [data-testid="agent-resumable"]        L3 可续开区块
//   [data-testid="agent-resumable-empty"]  空态（“没有可续开的会话”）
//   [data-testid="agent-resumable-item"]   可续开行
//   [data-testid="agent-resume-title"]     行标题（票 16 摘要优先；票 17 兜底
//                                          “未命名对话 · 短标识”）
//   [data-testid="agent-resume-agent"]     行内代理名徽标（票 17 用户追问）
//   [data-testid="agent-resume-key"]       副行短标识（会话 ID 前 8 位 hex）
//   [data-testid="agent-resume-time"]      副行相对时间
//   [data-testid="agent-resume-fork"]      分叉标记（interactive=true 才有）
//   [data-testid="agent-resume-folder"]    归属目录（末段 + title 全路径）
//   [data-testid="agent-resume"]           行内“继续”按钮
//   [data-testid="sessions-subtree-note"]  L3 覆盖范围说明文案（用户追问）
//   [data-testid="sessions-local"]         L1“本机会话”分组区（hook 会话）
//   [data-testid="sessions-local-title"]   本机会话区标题
//   [data-testid="chat-session-item"]      分组列表行（组件契约，见
//                                            ChatSessionList.spec.ts）
//   [data-testid="chat-session-local"]     会话行“本机”小字（source≠agent）
// 端点在测试里全部 mock；创建/续开跳转目标为对话工作台 /chat/{id}（票 08）。
// 旧用例“没有在线代理时表单禁用并提示”随钻取化退役：L2/L3 弹层只能从在
// 线代理的层级进入，无在线代理时 L1 卡片禁用（见 L1 用例），表单不可达。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import SessionsView from '@/views/SessionsView.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { DOMWrapper, VueWrapper } from '@vue/test-utils'
import type { AgentDir, AgentProxy, ResumableSession, SessionSummary } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))

// vant 只替身 showConfirmDialog（接管原对话的确认弹窗，票 19 方案 C）：
// 弹窗是异步挂载的节点，断言落在调用参数与后续请求上；其余导出全量照旧，
// UI 渲染不受影响。
const showConfirmDialogMock = vi.hoisted(() => vi.fn())

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showConfirmDialog: showConfirmDialogMock }
})

vi.mock('@/api/endpoints', () => ({
  listClaudeSessions: vi.fn(),
  listAgentProxies: vi.fn(),
  createAgentSession: vi.fn(),
  listResumableSessions: vi.fn(),
  listAgentDirs: vi.fn(),
  resumeAgentSession: vi.fn(),
  stopAllAgentSessions: vi.fn(),
  interruptSession: vi.fn(),
}))

const listClaudeSessions = vi.mocked(endpoints.listClaudeSessions)
const listAgentProxies = vi.mocked(endpoints.listAgentProxies)
const createAgentSession = vi.mocked(endpoints.createAgentSession)
const listResumableSessions = vi.mocked(endpoints.listResumableSessions)
const listAgentDirs = vi.mocked(endpoints.listAgentDirs)
const resumeAgentSession = vi.mocked(endpoints.resumeAgentSession)
const stopAllAgentSessions = vi.mocked(endpoints.stopAllAgentSessions)

// vue-router：创建/续开后的跳转与会话行进详情都走 push。
vi.mock('vue-router', () => ({
  useRoute: () => ({ params: {}, query: {} }),
  useRouter: () => ({ push: pushMock }),
}))

function proxyRow(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return {
    agent_id: 'ag-1',
    name: '工作机',
    online: true,
    folders: ['/x/hermes', '/y/blog'],
    running_sessions: 2,
    ...overrides,
  }
}

function resumableRow(overrides: Partial<ResumableSession> = {}): ResumableSession {
  return {
    session_id: 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d',
    display_name: '修复登录页',
    summary: '先把失败的用例跑绿',
    created_at: new Date(Date.now() - 3 * 60_000).toISOString(),
    interactive: false,
    folder: '',
    ...overrides,
  }
}

function sessionRow(overrides: Partial<SessionSummary> = {}): SessionSummary {
  return {
    id: 'sess-a',
    state: 'running',
    project_name: 'hermes',
    cwd: '/x/hermes',
    token_name: '工作机',
    title: '',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    pending_requests: 0,
    last_event_at: new Date(Date.now() - 3 * 60_000).toISOString(),
    created_at: '2026-01-01T00:00:00Z',
    source: 'agent',
    ...overrides,
  }
}

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function mountPage(): VueWrapper {
  return mountWithApp(SessionsView) as VueWrapper
}

function cardOf(wrapper: VueWrapper, marker: string): DOMWrapper<Element> {
  const card = wrapper.findAll('[data-testid="agent-proxy-row"]').find((node) => node.text().includes(marker))
  expect(card, `找不到代理 ${marker} 的卡片`).toBeDefined()
  return card!
}

async function drillToL2(wrapper: VueWrapper, marker = '工作机'): Promise<void> {
  await cardOf(wrapper, marker).trigger('click')
  await flush()
}

async function drillToL3(wrapper: VueWrapper, marker = 'hermes'): Promise<void> {
  await drillToL2(wrapper)
  const row = wrapper.findAll('[data-testid="folder-row"]').find((node) => node.text().includes(marker))
  expect(row, `找不到根目录 ${marker} 的行`).toBeDefined()
  await row!.trigger('click')
  await flush()
}

function resumableItemOf(wrapper: VueWrapper, marker: string): DOMWrapper<Element> {
  const item = wrapper.findAll('[data-testid="agent-resumable-item"]').find((node) => node.text().includes(marker))
  expect(item, `找不到可续开条目 ${marker}`).toBeDefined()
  return item!
}

// toastTexts 收集当前页面上的 toast 文案：断言“出现过这条消息”而不依赖
// DOM 顺序（vant 的 toast 挂在 body，先前的用例可能留下旧 toast）。
function toastTexts(): string[] {
  return Array.from(document.querySelectorAll('.van-toast')).map((node) => node.textContent ?? '')
}

beforeEach(() => {
  setActivePinia(createPinia())
  // WHY 不清 document.body：vant 的 toast 单例 teleport 到 body 且跨用例
  // 复用同一实例，清掉 body 会让后续 toast 渲染进已脱离文档的旧节点；
  // toastTexts() 按“出现过这条消息”断言，容忍残留节点。
  pushMock.mockReset()
  listClaudeSessions.mockReset()
  listAgentProxies.mockReset()
  createAgentSession.mockReset()
  listResumableSessions.mockReset()
  listAgentDirs.mockReset()
  resumeAgentSession.mockReset()
  stopAllAgentSessions.mockReset()
  stopAllAgentSessions.mockResolvedValue({ stopped: 0 })
  listClaudeSessions.mockResolvedValue([])
  listAgentProxies.mockResolvedValue([proxyRow()])
  createAgentSession.mockResolvedValue({ claude_session_id: 'cs-new' })
  listResumableSessions.mockResolvedValue([])
  listAgentDirs.mockResolvedValue([])
  resumeAgentSession.mockResolvedValue({ claude_session_id: 'cs-res' })
})

describe('L1 代理卡片（票 17，spec 决策 26）', () => {
  it('卡片齐全：名称、在线/离线徽标、运行中数、白名单根数、末段预览 + 溢出 +N', async () => {
    listAgentProxies.mockResolvedValue([
      proxyRow({ folders: ['/x/hermes', '/y/blog', '/z/notes', '/w/extra'] }),
      proxyRow({ agent_id: 'ag-2', name: '备用机', online: false, folders: ['/q/one'], running_sessions: 0 }),
    ])
    const wrapper = mountPage()
    await flush()

    expect(wrapper.findAll('[data-testid="agent-proxy-row"]')).toHaveLength(2)
    const online = cardOf(wrapper, '工作机')
    expect(online.find('[data-testid="proxy-card-name"]').text()).toBe('工作机')
    expect(online.find('[data-testid="agent-proxy-state"]').text()).toBe('在线')
    expect(online.find('[data-testid="agent-proxy-sessions"]').text()).toContain('2 个工作中')
    expect(online.find('[data-testid="proxy-card-folder-count"]').text()).toBe('4 个允许的文件夹')
    const chips = online.findAll('[data-testid="agent-proxy-folders"] .proxy-card__folder')
    expect(chips.map((chip) => chip.text()), '预览只留末段，最多 3 个').toEqual(['hermes', 'blog', 'notes'])
    expect(chips[0]!.attributes('title')).toBe('/x/hermes')
    expect(online.find('[data-testid="proxy-card-more"]').text()).toBe('+1')

    const offline = cardOf(wrapper, '备用机')
    expect(offline.find('[data-testid="agent-proxy-state"]').text()).toBe('离线')
    expect(offline.attributes('disabled'), '离线卡禁用（cardOf 命中的就是卡片根元素）').toBeDefined()
  })

  it('点在线卡进 L2（面包屑=代理名）；返回回 L1', async () => {
    const wrapper = mountPage()
    await flush()
    await drillToL2(wrapper)

    expect(wrapper.find('[data-testid="folder-row"]').exists(), '在线卡点击后进入 L2 根目录列表').toBe(true)
    expect(wrapper.find('[data-testid="sessions-crumb"]').text()).toBe('工作机')
    expect(wrapper.find('[data-testid="agent-proxy-row"]').exists(), 'L2 不再显示卡片列表').toBe(false)

    await wrapper.find('[data-testid="sessions-back"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="agent-proxy-row"]').exists(), '返回后回到 L1 卡片').toBe(true)
    expect(wrapper.find('[data-testid="folder-row"]').exists()).toBe(false)
  })

  it('离线卡点击不进 L2', async () => {
    listAgentProxies.mockResolvedValue([proxyRow({ online: false, folders: ['/x/hermes'] })])
    const wrapper = mountPage()
    await flush()
    await cardOf(wrapper, '工作机').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="folder-row"]').exists(), '离线卡不可钻取').toBe(false)
  })

  it('接口不可用或没有代理时整个钻取区隐藏（优雅降级），不弹错误', async () => {
    listAgentProxies.mockResolvedValue(null) // 404：旧服务端没有该端点
    let wrapper = mountPage()
    await flush()
    expect(wrapper.find('[data-testid="agent-panel"]').exists(), '404 要隐藏钻取区').toBe(false)

    listAgentProxies.mockResolvedValue([]) // 没有任何代理 token
    wrapper = mountPage()
    await flush()
    expect(wrapper.find('[data-testid="agent-panel"]').exists(), '空列表要隐藏钻取区').toBe(false)

    listAgentProxies.mockRejectedValue(new ApiError(0, 'network_error', '网络不可用'))
    wrapper = mountPage()
    await flush(8)
    expect(wrapper.find('[data-testid="agent-panel"]').exists(), '请求失败要隐藏钻取区且不弹错误').toBe(false)
    expect(toastTexts(), '代理加载失败不弹错误（增强入口，不挡会话列表）').toEqual([])
  })

  it('hook 会话留在 L1“本机会话”分组区，代理会话不混入', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'hook-1', display_name: '本地任务', source: 'hook' }),
      sessionRow({ id: 'agent-1', display_name: '远程任务', source: 'agent' }),
    ])
    const wrapper = mountPage()
    await flush()

    expect(wrapper.find('[data-testid="sessions-local"]').exists(), '本机会话区可见').toBe(true)
    expect(wrapper.find('[data-testid="sessions-local-title"]').text()).toBe('本机对话')
    const rows = wrapper.findAll('[data-testid="chat-session-item"]')
    expect(rows.some((node) => node.text().includes('本地任务')), 'hook 会话在本机会话区').toBe(true)
    expect(rows.some((node) => node.text().includes('远程任务')), '代理会话不混进 L1').toBe(false)
  })

  it('手动刷新重拉代理、会话列表，L3 下还重拉可续开', async () => {
    const wrapper = mountPage()
    await flush()
    expect(listAgentProxies).toHaveBeenCalledTimes(1)
    expect(listClaudeSessions).toHaveBeenCalledTimes(1)

    await wrapper.find('[data-testid="agent-refresh"]').trigger('click')
    await flush()
    expect(listAgentProxies).toHaveBeenCalledTimes(2)
    expect(listClaudeSessions).toHaveBeenCalledTimes(2)

    await drillToL3(wrapper)
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/x/hermes')
    await wrapper.find('[data-testid="agent-refresh"]').trigger('click')
    await flush()
    expect(listResumableSessions).toHaveBeenLastCalledWith('ag-1', '/x/hermes')
  })
})

describe('L2 白名单根目录（票 17，spec 决策 26）', () => {
  it('每行=根目录末段（title 全路径）+ 子树会话数（客户端计数，hook 不计入）', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'in-root', source: 'agent', cwd: '/x/hermes' }),
      sessionRow({ id: 'in-sub', source: 'agent', cwd: '/x/hermes/sub/deep' }),
      sessionRow({ id: 'other-root', source: 'agent', cwd: '/y/blog' }),
      sessionRow({ id: 'hook-in-subtree', source: 'hook', cwd: '/x/hermes' }),
      sessionRow({ id: 'elsewhere', source: 'agent', cwd: '/elsewhere' }),
    ])
    const wrapper = mountPage()
    await flush()
    await drillToL2(wrapper)

    const rows = wrapper.findAll('[data-testid="folder-row"]')
    expect(rows).toHaveLength(2)
    const hermes = rows.find((node) => node.text().includes('hermes'))!
    expect(hermes.find('[data-testid="folder-row-name"]').text()).toBe('hermes')
    expect(hermes.find('[data-testid="folder-row-name"]').attributes('title')).toBe('/x/hermes')
    expect(hermes.find('[data-testid="folder-row-count"]').text()).toContain('2', '子树内代理会话计数')
    const blog = rows.find((node) => node.text().includes('blog'))!
    expect(blog.find('[data-testid="folder-row-count"]').text()).toContain('1')
  })

  it('点根目录行进 L3：面包屑=代理名 / 根末段', async () => {
    const wrapper = mountPage()
    await flush()
    await drillToL3(wrapper, 'blog')
    expect(wrapper.find('[data-testid="sessions-crumb"]').text()).toBe('工作机 / blog')
    expect(wrapper.find('[data-testid="agent-resumable"]').exists(), 'L3 有可续开区块').toBe(true)
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/y/blog')
  })

  it('没有白名单根目录：L2 空态文案（票 18：引导去电脑上添加文件夹）', async () => {
    listAgentProxies.mockResolvedValue([proxyRow({ folders: [] })])
    const wrapper = mountPage()
    await flush()
    await drillToL2(wrapper)
    expect(wrapper.find('[data-testid="folder-row"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('还没有允许的文件夹')
    expect(wrapper.text()).toContain('电脑')
  })
})

describe('新建远程会话（票 05 迁移；预填代理与根，票 17）', () => {
  it('L2 行内入口预填代理与根：弹层表单可直接创建，跳对话页签', async () => {
    const wrapper = mountPage()
    await flush()
    await drillToL2(wrapper)

    await wrapper.findAll('[data-testid="folder-row"]')[0]!.find('[data-testid="agent-new-session"]').trigger('click')
    await flush()

    const agentSelect = wrapper.find<HTMLSelectElement>('[data-testid="agent-form-agent"]')
    expect(agentSelect.element.value, '代理预填为当前钻取代理').toBe('ag-1')
    expect(agentSelect.findAll('option').map((option) => option.element.value), '下拉仍只列在线代理').toEqual(['ag-1'])
    expect(wrapper.find<HTMLSelectElement>('[data-testid="agent-form-folder"]').element.value, '根目录预填为所在行').toBe(
      '/x/hermes',
    )

    const submit = wrapper.find('[data-testid="agent-form-submit"]')
    expect(submit.attributes('disabled'), '首条消息为空不能提交').toBeDefined()
    await wrapper.find('[data-testid="agent-form-text"]').setValue('把登录页修好')
    expect(submit.attributes('disabled'), '填了首条消息就可以提交').toBeUndefined()
    await submit.trigger('click')
    await flush()

    expect(createAgentSession).toHaveBeenCalledTimes(1)
    expect(createAgentSession).toHaveBeenCalledWith({ agent_id: 'ag-1', folder: '/x/hermes', text: '把登录页修好' })
    expect(pushMock).toHaveBeenCalledWith('/chat/cs-new')
  })

  it('弹层表单仍可改代理与目录（预填只是初始值），取消收起', async () => {
    listAgentProxies.mockResolvedValue([proxyRow(), proxyRow({ agent_id: 'ag-2', name: '备机', online: true, folders: ['/y/blog'] })])
    const wrapper = mountPage()
    await flush()
    await drillToL2(wrapper)
    await wrapper.findAll('[data-testid="folder-row"]')[0]!.find('[data-testid="agent-new-session"]').trigger('click')
    await flush()

    await wrapper.find('[data-testid="agent-form-folder"]').setValue('/y/blog')
    await wrapper.find('[data-testid="agent-form-text"]').setValue('换目录创建')
    await wrapper.find('[data-testid="agent-form-submit"]').trigger('click')
    await flush()
    expect(createAgentSession).toHaveBeenCalledWith({ agent_id: 'ag-1', folder: '/y/blog', text: '换目录创建' })
    expect(pushMock).toHaveBeenCalledWith('/chat/cs-new')

    // 取消：弹层收起，表单从 DOM 卸载。
    await wrapper.findAll('[data-testid="folder-row"]')[1]!.find('[data-testid="agent-new-session"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="agent-form-text"]').exists()).toBe(true)
    await wrapper.find('[data-testid="agent-form-cancel"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="agent-form-text"]').exists(), '取消后表单收起').toBe(false)
  })

  it('创建失败（409 代理离线等）toast 显示服务端消息，不跳转', async () => {
    createAgentSession.mockRejectedValue(new ApiError(409, 'agent_offline', '代理离线，等代理上线再试'))
    const wrapper = mountPage()
    await flush()
    await drillToL2(wrapper)
    await wrapper.findAll('[data-testid="folder-row"]')[0]!.find('[data-testid="agent-new-session"]').trigger('click')
    await flush()
    await wrapper.find('[data-testid="agent-form-text"]').setValue('把登录页修好')
    await wrapper.find('[data-testid="agent-form-submit"]').trigger('click')
    await flush(8)

    expect(toastTexts().some((text) => text.includes('代理离线，等代理上线再试')), '要展示服务端错误消息').toBe(true)
    expect(pushMock, '失败不跳转').not.toHaveBeenCalled()
  })
})

// 停止全部远程对话（票 23）：L1 头部的一次性危险动作——确认弹窗写明影响
// 范围，取消不发请求；确认后调用端点并按条数 toast。
describe('停止全部远程对话（票 23）', () => {
  async function mountL1(): Promise<VueWrapper> {
    const wrapper = mountPage()
    await flush()
    return wrapper
  }

  it('点击后先弹确认：取消不发请求，确认才调用并展示条数 toast', async () => {
    showConfirmDialogMock.mockReset()
    stopAllAgentSessions.mockResolvedValue({ stopped: 2 })
    const wrapper = await mountL1()

    // 用户取消：弹窗 reject，什么都不发。
    showConfirmDialogMock.mockRejectedValueOnce(new Error('cancel'))
    await wrapper.find('[data-testid="agent-stop-all"]').trigger('click')
    await flush()
    expect(showConfirmDialogMock).toHaveBeenCalledTimes(1)
    const warn = showConfirmDialogMock.mock.calls[0]![0].message as string
    expect(warn).toContain('停止')
    expect(warn).toContain('全部')
    expect(stopAllAgentSessions, '取消不发请求').not.toHaveBeenCalled()
    expect(pushMock, '停止不跳转').not.toHaveBeenCalled()

    // 用户确认：调用端点，toast 报告已停止条数。
    showConfirmDialogMock.mockResolvedValueOnce('confirm')
    await wrapper.find('[data-testid="agent-stop-all"]').trigger('click')
    await flush(8)
    expect(stopAllAgentSessions).toHaveBeenCalledTimes(1)
    expect(toastTexts().some((text) => text.includes('已停止 2 个远程对话')), '按条数提示').toBe(true)
  })

  it('端点失败：toast 服务端消息，不误报成功', async () => {
    showConfirmDialogMock.mockReset()
    stopAllAgentSessions.mockRejectedValue(new ApiError(500, 'internal', '停止失败，稍后再试'))
    const wrapper = await mountL1()

    showConfirmDialogMock.mockResolvedValueOnce('confirm')
    await wrapper.find('[data-testid="agent-stop-all"]').trigger('click')
    await flush(8)
    expect(stopAllAgentSessions).toHaveBeenCalledTimes(1)
    expect(toastTexts().some((text) => text.includes('停止失败，稍后再试')), '失败要可见').toBe(true)
  })
})

describe('子目录选择（票 12 迁移，白名单子树）', () => {
  function openForm(wrapper: VueWrapper): Promise<void> {
    return wrapper.findAll('[data-testid="folder-row"]')[0]!.find('[data-testid="agent-new-session"]').trigger('click')
  }

  it('选根后出现子目录下拉：首项“（根目录本身）”，其余是代理回报的直属子目录', async () => {
    listAgentDirs.mockResolvedValue([
      { name: 'subproj', path: '/x/hermes/subproj' },
      { name: 'tools', path: '/x/hermes/tools' },
    ] satisfies AgentDir[])
    const wrapper = mountPage()
    await flush()
    await drillToL2(wrapper)
    await openForm(wrapper)
    await flush()

    expect(listAgentDirs).toHaveBeenCalledWith('ag-1', '/x/hermes')
    const subdir = wrapper.find('[data-testid="agent-form-subdir"]')
    expect(subdir.exists(), '选定了根目录就渲染子目录下拉').toBe(true)
    expect(
      subdir.findAll('option').map((option) => option.element.value),
      '首项空值=根目录本身，其余按代理回报',
    ).toEqual(['', '/x/hermes/subproj', '/x/hermes/tools'])
    expect(subdir.text()).toContain('（根目录本身）')
    expect(subdir.text()).toContain('subproj')
  })

  it('选子目录后创建按子目录完整路径（白名单根放行其子树）', async () => {
    listAgentDirs.mockResolvedValue([{ name: 'subproj', path: '/x/hermes/subproj' }])
    const wrapper = mountPage()
    await flush()
    await drillToL2(wrapper)
    await openForm(wrapper)
    await flush()

    await wrapper.find('[data-testid="agent-form-subdir"]').setValue('/x/hermes/subproj')
    await wrapper.find('[data-testid="agent-form-text"]').setValue('在子目录里跑一轮')
    await wrapper.find('[data-testid="agent-form-submit"]').trigger('click')
    await flush()
    expect(createAgentSession).toHaveBeenCalledWith({
      agent_id: 'ag-1',
      folder: '/x/hermes/subproj',
      text: '在子目录里跑一轮',
    })
    expect(pushMock).toHaveBeenCalledWith('/chat/cs-new')
  })

  it('换根目录时子目录选择回“根目录本身”并按新根重拉子目录', async () => {
    listAgentDirs.mockImplementation((agentId: string, folder: string) => {
      expect(agentId).toBe('ag-1')
      return Promise.resolve(folder === '/x/hermes' ? [{ name: 'subproj', path: '/x/hermes/subproj' }] : [{ name: 'posts', path: '/y/blog/posts' }])
    })
    const wrapper = mountPage()
    await flush()
    await drillToL2(wrapper)
    await openForm(wrapper)
    await flush()
    await wrapper.find('[data-testid="agent-form-subdir"]').setValue('/x/hermes/subproj')
    await flush()

    await wrapper.find('[data-testid="agent-form-folder"]').setValue('/y/blog')
    await flush()
    const subdir = wrapper.find<HTMLSelectElement>('[data-testid="agent-form-subdir"]')
    expect(subdir.element.value, '换根后子目录回“根目录本身”（空值）').toBe('')
    expect(listAgentDirs).toHaveBeenLastCalledWith('ag-1', '/y/blog')
    expect(subdir.text()).toContain('posts', '子目录选项按新根重拉')

    // 未重选子目录时创建用的是新根目录本身。
    await wrapper.find('[data-testid="agent-form-text"]').setValue('回到根目录')
    await wrapper.find('[data-testid="agent-form-submit"]').trigger('click')
    await flush()
    expect(createAgentSession).toHaveBeenCalledWith({
      agent_id: 'ag-1',
      folder: '/y/blog',
      text: '回到根目录',
    })
  })

  it('子目录列举失败降级：只剩“（根目录本身）”仍可创建，错误 toast 可见', async () => {
    listAgentDirs.mockRejectedValue(new ApiError(504, 'agent_offline', '代理未响应'))
    const wrapper = mountPage()
    await flush()
    await drillToL2(wrapper)
    await openForm(wrapper)
    await flush(8)

    const subdir = wrapper.find('[data-testid="agent-form-subdir"]')
    expect(subdir.findAll('option'), '失败降级为只有根目录本身').toHaveLength(1)
    // toast 先断言（列举失败的那一刻就在）：vant toast 约 2 秒自动消失，
    // 后面创建流程的多次 flush 可能跨过它的寿命。
    expect(toastTexts().some((text) => text.includes('代理未响应')), '列举失败要可见').toBe(true)
    await wrapper.find('[data-testid="agent-form-text"]').setValue('根目录照常创建')
    await wrapper.find('[data-testid="agent-form-submit"]').trigger('click')
    await flush(8)
    expect(createAgentSession).toHaveBeenCalledWith({
      agent_id: 'ag-1',
      folder: '/x/hermes',
      text: '根目录照常创建',
    })
  })
})

describe('L3 会话列表（票 17，spec 决策 26）', () => {
  it('上半=该根子树的可续开列表（按代理+根拉取）；空态文案', async () => {
    const wrapper = mountPage()
    await flush()
    await drillToL3(wrapper)
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/x/hermes')

    const empty = wrapper.find('[data-testid="agent-resumable-empty"]')
    expect(empty.exists(), '可续开为空要有空态').toBe(true)
    expect(empty.text()).toBe('没有可以接着聊的对话')
  })

  it('可续开行：摘要标题 + 代理名徽标 + 短标识/相对时间 + 分叉标记 + 归属末段', async () => {
    listResumableSessions.mockResolvedValue([
      resumableRow({ summary: '改到一半的迁移脚本', interactive: true, folder: '/x/hermes/subtree/deep' }),
      resumableRow({ session_id: '99aabbcc-1122-4334-8556-a7b8c9d0e1f2', summary: '', display_name: '', created_at: '' }),
    ])
    const wrapper = mountPage()
    await flush()
    await drillToL3(wrapper)

    expect(wrapper.findAll('[data-testid="agent-resumable-item"]')).toHaveLength(2)
    const first = resumableItemOf(wrapper, '改到一半的迁移脚本')
    expect(first.find('[data-testid="agent-resume-title"]').text()).toBe('改到一半的迁移脚本')
    expect(first.find('[data-testid="agent-resume-agent"]').text(), '行内标注所属代理名').toBe('工作机')
    expect(first.find('[data-testid="agent-resume-key"]').text()).toBe('a1b2c3d4')
    expect(first.find('[data-testid="agent-resume-time"]').text()).toContain('分钟前')
    expect(first.find('[data-testid="agent-resume-fork"]').text()).toContain('另开新对话')
    expect(first.find('[data-testid="agent-resume-folder"]').text()).toBe('deep')
    expect(first.find('[data-testid="agent-resume-folder"]').attributes('title')).toBe('/x/hermes/subtree/deep')

    const bare = resumableItemOf(wrapper, '99aabbcc')
    expect(bare.find('[data-testid="agent-resume-title"]').text(), '摘要缺失兜底标题，UUID 不再上标题').toBe(
      '未命名对话 · 99aabbcc',
    )
    expect(bare.find('[data-testid="agent-resume-time"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="agent-resume"]')).toHaveLength(2)
  })

  it('乱码摘要与缺失一样兜底“未命名会话”，乱码不再上标题', async () => {
    listResumableSessions.mockResolvedValue([
      resumableRow({ session_id: '11dc2334-0000-4000-8000-000000000000', summary: '�������ȴ�����', display_name: '' }),
    ])
    const wrapper = mountPage()
    await flush()
    await drillToL3(wrapper)
    const item = resumableItemOf(wrapper, '11dc2334')
    expect(item.find('[data-testid="agent-resume-title"]').text()).toBe('未命名对话 · 11dc2334')
    expect(item.text()).not.toContain('�')
  })

  it('继续按钮按 interactive 传 fork、带 folder（票 19），跳返回会话的对话页签', async () => {
    listResumableSessions.mockResolvedValue([
      resumableRow({ session_id: 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d', interactive: true, folder: '/x/hermes/sub' }),
      resumableRow({ session_id: '99aabbcc-1122-4334-8556-a7b8c9d0e1f2', interactive: false, folder: '/x/hermes' }),
    ])
    const wrapper = mountPage()
    await flush()
    await drillToL3(wrapper)

    const buttons = wrapper.findAll('[data-testid="agent-resume"]')
    await buttons[0]!.trigger('click')
    await flush()
    // 票 19：folder 带条目归属目录——源对话没有 Hermes 行时服务端用它补 cwd。
    expect(resumeAgentSession).toHaveBeenLastCalledWith({
      agent_id: 'ag-1',
      session_id: 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d',
      fork: true,
      folder: '/x/hermes/sub',
    })
    expect(pushMock).toHaveBeenLastCalledWith('/chat/cs-res')

    await buttons[1]!.trigger('click')
    await flush()
    expect(resumeAgentSession).toHaveBeenLastCalledWith({
      agent_id: 'ag-1',
      session_id: '99aabbcc-1122-4334-8556-a7b8c9d0e1f2',
      fork: false,
      folder: '/x/hermes',
    })
  })

  it('接管按钮（票 19 方案 C）：确认弹窗后才以 mode=takeover 调用，取消不发请求', async () => {
    showConfirmDialogMock.mockReset()
    listResumableSessions.mockResolvedValue([
      resumableRow({ session_id: 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d', interactive: true, folder: '/x/hermes/sub' }),
    ])
    const wrapper = mountPage()
    await flush()
    await drillToL3(wrapper)

    // 用户取消：弹窗 reject，不发请求、不跳转。
    showConfirmDialogMock.mockRejectedValueOnce(new Error('cancel'))
    await wrapper.find('[data-testid="agent-takeover"]').trigger('click')
    await flush()
    expect(showConfirmDialogMock).toHaveBeenCalledTimes(1)
    // 弹窗文案醒目写明并发写风险（票 19 方案 C 验收），并含票 22 的两条
    // 补强：①确认电脑上的 Claude（含交互窗口）已完全停止；②本机聊过的
    // 内容会进入远程对话上下文。
    const takeoverMessage = showConfirmDialogMock.mock.calls[0]![0].message as string
    expect(takeoverMessage).toContain('同时')
    expect(takeoverMessage).toContain('完全停止')
    expect(takeoverMessage).toContain('聊过的内容')
    expect(resumeAgentSession).not.toHaveBeenCalled()

    // 用户确认：以 mode=takeover 调用（服务端下发原地 --resume）。
    showConfirmDialogMock.mockResolvedValueOnce('confirm')
    await wrapper.find('[data-testid="agent-takeover"]').trigger('click')
    await flush()
    expect(resumeAgentSession).toHaveBeenLastCalledWith({
      agent_id: 'ag-1',
      session_id: 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d',
      folder: '/x/hermes/sub',
      mode: 'takeover',
    })
    expect(pushMock).toHaveBeenLastCalledWith('/chat/cs-res')
  })

  it('下半=该子树的活跃代理会话（分组照旧）：子树外与 hook 会话不出现，来源小字随迁（票 34）', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'in-subtree', display_name: '远程任务', source: 'agent', cwd: '/x/hermes' }),
      sessionRow({ id: 'outside', display_name: '别处任务', source: 'agent', cwd: '/elsewhere' }),
      sessionRow({ id: 'local', display_name: '本地任务', source: 'hook', cwd: '/x/hermes' }),
    ])
    const wrapper = mountPage()
    await flush()
    await drillToL3(wrapper)

    const rows = wrapper.findAll('[data-testid="chat-session-item"]')
    expect(rows.some((node) => node.text().includes('远程任务')), '子树内代理会话在 L3').toBe(true)
    expect(rows.some((node) => node.text().includes('别处任务')), '子树外会话不出现').toBe(false)
    expect(rows.some((node) => node.text().includes('本地任务')), 'hook 会话不混进代理层级').toBe(false)
    const row = rows.find((node) => node.text().includes('远程任务'))!
    // 票 34：“远程”chip 删除——代理行不标来源（少数派 hook 行才标“本机”）。
    expect(row.find('[data-testid="chat-session-local"]').exists(), '代理行不标“本机”').toBe(false)
  })

  it('L3 说明文案：覆盖范围与边界提示可见（白话，不含术语）', async () => {
    const wrapper = mountPage()
    await flush()
    await drillToL3(wrapper)
    const note = wrapper.find('[data-testid="sessions-subtree-note"]').text()
    expect(note).toContain('文件夹')
    expect(note).toContain('助手')
    // 白话对照（票 18 方向）：说明里不出现“白名单/session”这类术语。
    expect(note).not.toContain('白名单')
    expect(note).not.toContain('session')
  })

  it('L3 头部新建入口预填代理与根', async () => {
    const wrapper = mountPage()
    await flush()
    await drillToL3(wrapper, 'blog')
    await wrapper.find('[data-testid="agent-new-session"]').trigger('click')
    await flush()
    expect(wrapper.find<HTMLSelectElement>('[data-testid="agent-form-agent"]').element.value).toBe('ag-1')
    expect(wrapper.find<HTMLSelectElement>('[data-testid="agent-form-folder"]').element.value).toBe('/y/blog')
  })

  it('L3 返回回 L2（代理与根列表保留），再返回回 L1', async () => {
    const wrapper = mountPage()
    await flush()
    await drillToL3(wrapper)
    await wrapper.find('[data-testid="sessions-back"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="folder-row"]').exists(), '返回到 L2 根目录列表').toBe(true)
    expect(wrapper.find('[data-testid="agent-resumable"]').exists()).toBe(false)
    await wrapper.find('[data-testid="sessions-back"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="agent-proxy-row"]').exists(), '再返回到 L1 卡片').toBe(true)
  })

  it('会话行进会话详情（既有导航语义随迁）：push /sessions/{id}', async () => {
    listClaudeSessions.mockResolvedValue([sessionRow({ id: 'sess-a', source: 'agent', cwd: '/x/hermes' })])
    const wrapper = mountPage()
    await flush()
    await drillToL3(wrapper)
    const row = wrapper.findAll('[data-testid="chat-session-item"]')[0]!
    await row.trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/sessions/sess-a')
  })
})

describe('空态即引导（票 18，spec 决策 28）', () => {
  it('还没有任何远程助手：给“先在电脑上启动”引导与接入码页入口；本机会话列表保留', async () => {
    listAgentProxies.mockResolvedValue([])
    listClaudeSessions.mockResolvedValue([sessionRow({ id: 'hook-1', display_name: '本地任务', source: 'hook' })])
    const wrapper = mountPage()
    await flush()

    const guide = wrapper.find('[data-testid="agent-guide"]')
    expect(guide.exists(), '空态引导可见').toBe(true)
    expect(guide.text()).toContain('电脑')
    expect(guide.text()).toContain('启动')
    const access = wrapper.find('[data-testid="agent-guide-access"]')
    expect(access.exists(), '指向接入码页的入口').toBe(true)
    await access.trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/tokens')
    expect(wrapper.find('[data-testid="sessions-local"]').exists(), '本机会话区保留').toBe(true)
  })

  it('远程助手都不在线：L1 给“先在电脑上启动”的提示行', async () => {
    listAgentProxies.mockResolvedValue([proxyRow({ online: false })])
    const wrapper = mountPage()
    await flush()
    expect(wrapper.find('[data-testid="agent-offline-hint"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="agent-offline-hint"]').text()).toContain('电脑')
  })
})
