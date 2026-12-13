// 代理面板与新建远程会话入口用例（remote-agent 票 05，spec 3.11）：
// 会话列表页顶部的代理面板（在线代理/白名单/运行中会话数）、面板内“新建
// 远程会话”（选在线代理→选白名单目录→首条消息，ADR-0014 决定交互会话
// 续开一律分叉）与“可续开”列表，以及会话行的“远程”来源标记。
//
// 契约（给实现者的 testid 清单）：
//   [data-testid="agent-panel"]            面板根元素；代理接口不可用
//                                          （404/失败）或没有任何代理时整
//                                          个面板不渲染（票 13 推送开关的
//                                          降级模式）
//   [data-testid="agent-refresh"]          手动刷新按钮（在线状态暂不接事件）
//   [data-testid="agent-proxy-row"]        代理行
//   [data-testid="agent-proxy-state"]      在线状态徽标（在线/离线）
//   [data-testid="agent-proxy-folders"]    白名单目录列表（无目录不渲染）
//   [data-testid="agent-proxy-sessions"]   运行中会话数
//   [data-testid="agent-new-session"]      “新建远程会话”按钮
//   [data-testid="agent-form-agent"]       代理下拉（仅 online 的代理）
//   [data-testid="agent-form-folder"]      目录下拉（选中代理的白名单根）
//   [data-testid="agent-form-subdir"]      子目录下拉（票 12：根下直属子目录，
//                                          首项“（根目录本身）”值为空串）
//   [data-testid="agent-form-text"]        首条消息 textarea（必填）
//   [data-testid="agent-form-submit"]      创建按钮；代理/目录/消息缺一禁用
//   [data-testid="agent-form-cancel"]      收起表单
//   [data-testid="agent-resumable"]        可续开区块
//   [data-testid="agent-resumable-empty"]  空态（“没有可续开的会话”）
//   [data-testid="agent-resumable-item"]   可续开行
//   [data-testid="agent-resume-title"]     行标题（票 16：首条消息摘要，
//                                          缺则回退短标识，UUID 不上标题）
//   [data-testid="agent-resume-key"]       副行短标识（会话 ID 前 8 位 hex）
//   [data-testid="agent-resume-time"]      副行相对时间
//   [data-testid="agent-resume-fork"]      分叉标记（interactive=true 才有）
//   [data-testid="agent-resume-folder"]    归属目录（票 16：末段 + title 全路径）
//   [data-testid="agent-resume"]           行内“继续”按钮
//   [data-testid="chat-session-remote"]    会话行的“远程”来源标记（票 16 起
//                                          列表是工作台分组组件，source=agent
//                                          才渲染）
// 端点契约（后端由后续票实现，见 endpoints.ts 注释）：列表/新建/可续开/
// 子目录/续开在测试里全部 mock，跳转目标为对话工作台 /chat/{id}（票 08）。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import SessionsView from '@/views/SessionsView.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { DOMWrapper, VueWrapper } from '@vue/test-utils'
import type { AgentDir, AgentProxy, ResumableSession, SessionSummary } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))

vi.mock('@/api/endpoints', () => ({
  listClaudeSessions: vi.fn(),
  listAgentProxies: vi.fn(),
  createAgentSession: vi.fn(),
  listResumableSessions: vi.fn(),
  listAgentDirs: vi.fn(),
  resumeAgentSession: vi.fn(),
}))

const listClaudeSessions = vi.mocked(endpoints.listClaudeSessions)
const listAgentProxies = vi.mocked(endpoints.listAgentProxies)
const createAgentSession = vi.mocked(endpoints.createAgentSession)
const listResumableSessions = vi.mocked(endpoints.listResumableSessions)
const listAgentDirs = vi.mocked(endpoints.listAgentDirs)
const resumeAgentSession = vi.mocked(endpoints.resumeAgentSession)

// vue-router：面板创建/续开后的跳转与行内 van-cell 的 to 都走 push。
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

function rowOf(wrapper: VueWrapper, marker: string): DOMWrapper<Element> {
  const row = wrapper.findAll('[data-testid="agent-proxy-row"]').find((node) => node.text().includes(marker))
  expect(row, `找不到代理 ${marker} 的行`).toBeDefined()
  return row!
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

async function openForm(wrapper: VueWrapper): Promise<void> {
  await wrapper.find('[data-testid="agent-new-session"]').trigger('click')
}

beforeEach(() => {
  setActivePinia(createPinia())
  pushMock.mockReset()
  listClaudeSessions.mockReset()
  listAgentProxies.mockReset()
  createAgentSession.mockReset()
  listResumableSessions.mockReset()
  listAgentDirs.mockReset()
  resumeAgentSession.mockReset()
  listClaudeSessions.mockResolvedValue([])
  listAgentProxies.mockResolvedValue([proxyRow()])
  createAgentSession.mockResolvedValue({ claude_session_id: 'cs-new' })
  listResumableSessions.mockResolvedValue([])
  listAgentDirs.mockResolvedValue([])
  resumeAgentSession.mockResolvedValue({ claude_session_id: 'cs-res' })
})

describe('代理面板（票 05）', () => {
  it('代理行齐全：名称、在线/离线徽标、白名单目录、运行中会话数', async () => {
    listAgentProxies.mockResolvedValue([
      proxyRow(),
      proxyRow({ agent_id: 'ag-2', name: '备用机', online: false, folders: [], running_sessions: 0 }),
    ])
    const wrapper = mountPage()
    await flush()

    expect(wrapper.findAll('[data-testid="agent-proxy-row"]')).toHaveLength(2)
    const online = rowOf(wrapper, '工作机')
    expect(online.find('[data-testid="agent-proxy-state"]').text()).toBe('在线')
    const folders = online.find('[data-testid="agent-proxy-folders"]')
    expect(folders.exists(), '在线代理行要有白名单目录').toBe(true)
    expect(folders.text()).toContain('/x/hermes')
    expect(folders.text()).toContain('/y/blog')
    expect(online.find('[data-testid="agent-proxy-sessions"]').text()).toContain('2 个运行中')

    const offline = rowOf(wrapper, '备用机')
    expect(offline.find('[data-testid="agent-proxy-state"]').text()).toBe('离线')
    expect(offline.find('[data-testid="agent-proxy-folders"]').exists(), '没有白名单就不渲染目录列表').toBe(false)
  })

  it('接口不可用或没有代理时整个面板隐藏（优雅降级）', async () => {
    listAgentProxies.mockResolvedValue(null) // 404：旧服务端没有该端点
    let wrapper = mountPage()
    await flush()
    expect(wrapper.find('[data-testid="agent-panel"]').exists(), '404 要隐藏面板').toBe(false)

    listAgentProxies.mockResolvedValue([]) // 没有任何代理 token
    wrapper = mountPage()
    await flush()
    expect(wrapper.find('[data-testid="agent-panel"]').exists(), '空列表要隐藏面板').toBe(false)

    listAgentProxies.mockRejectedValue(new ApiError(0, 'network_error', '网络不可用'))
    wrapper = mountPage()
    await flush(8)
    expect(wrapper.find('[data-testid="agent-panel"]').exists(), '请求失败要隐藏面板且不弹错误').toBe(false)
    expect(toastTexts(), '面板加载失败不弹错误（增强入口，不挡会话列表）').toEqual([])
  })

  it('手动刷新重拉代理与可续开列表', async () => {
    const wrapper = mountPage()
    await flush()
    expect(listAgentProxies).toHaveBeenCalledTimes(1)
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/x/hermes')

    await wrapper.find('[data-testid="agent-refresh"]').trigger('click')
    await flush()
    expect(listAgentProxies).toHaveBeenCalledTimes(2)
    expect(listResumableSessions).toHaveBeenLastCalledWith('ag-1', '/x/hermes')
  })
})

describe('新建远程会话（票 05）', () => {
  it('三步交互：选在线代理→选白名单目录→首条消息，创建后跳对话页签', async () => {
    const wrapper = mountPage()
    await flush()
    await openForm(wrapper)

    // 第一步：代理下拉只列在线代理，默认选中第一个在线代理。
    const agentSelect = wrapper.find('[data-testid="agent-form-agent"]')
    expect(agentSelect.findAll('option').map((option) => option.element.value)).toEqual(['ag-1'])
    // 默认目录落白名单第一个，可续开列表随默认选择拉取。
    expect(listResumableSessions).toHaveBeenCalledWith('ag-1', '/x/hermes')

    // 第二步：换目录 → 可续开列表按新目录重拉。
    await wrapper.find('[data-testid="agent-form-folder"]').setValue('/y/blog')
    await flush()
    expect(listResumableSessions).toHaveBeenLastCalledWith('ag-1', '/y/blog')

    // 第三步：首条消息必填，提交后带 {agent_id, folder, text}，跳对话页签。
    const submit = wrapper.find('[data-testid="agent-form-submit"]')
    expect(submit.attributes('disabled'), '首条消息为空不能提交').toBeDefined()
    await wrapper.find('[data-testid="agent-form-text"]').setValue('把登录页修好')
    expect(submit.attributes('disabled'), '填了首条消息就可以提交').toBeUndefined()
    await submit.trigger('click')
    await flush()

    expect(createAgentSession).toHaveBeenCalledTimes(1)
    expect(createAgentSession).toHaveBeenCalledWith({ agent_id: 'ag-1', folder: '/y/blog', text: '把登录页修好' })
    expect(pushMock).toHaveBeenCalledWith('/chat/cs-new')
  })

  it('没有在线代理时表单禁用并提示，不发出创建请求', async () => {
    listAgentProxies.mockResolvedValue([proxyRow({ online: false })])
    const wrapper = mountPage()
    await flush()
    await openForm(wrapper)

    expect(wrapper.find('[data-testid="agent-form-agent"]').findAll('option')).toHaveLength(0)
    expect(wrapper.text()).toContain('没有在线代理')
    const submit = wrapper.find('[data-testid="agent-form-submit"]')
    await wrapper.find('[data-testid="agent-form-text"]').setValue('随时待发')
    expect(submit.attributes('disabled'), '没有在线代理不能提交').toBeDefined()
    expect(createAgentSession).not.toHaveBeenCalled()
  })

  it('创建失败（409 代理离线等）toast 显示服务端消息，不跳转', async () => {
    createAgentSession.mockRejectedValue(new ApiError(409, 'agent_offline', '代理离线，等代理上线再试'))
    const wrapper = mountPage()
    await flush()
    await openForm(wrapper)
    await wrapper.find('[data-testid="agent-form-text"]').setValue('把登录页修好')
    await wrapper.find('[data-testid="agent-form-submit"]').trigger('click')
    await flush(8)

    expect(toastTexts().some((text) => text.includes('代理离线，等代理上线再试')), '要展示服务端错误消息').toBe(true)
    expect(pushMock, '失败不跳转').not.toHaveBeenCalled()
  })
})

describe('子目录选择（票 12，白名单子树）', () => {
  it('选根后出现子目录下拉：首项“（根目录本身）”，其余是代理回报的直属子目录', async () => {
    listAgentDirs.mockResolvedValue([
      { name: 'subproj', path: '/x/hermes/subproj' },
      { name: 'tools', path: '/x/hermes/tools' },
    ] satisfies AgentDir[])
    const wrapper = mountPage()
    await flush()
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

  it('选子目录后可续开与创建都按子目录完整路径（白名单根放行其子树）', async () => {
    listAgentDirs.mockResolvedValue([{ name: 'subproj', path: '/x/hermes/subproj' }])
    const wrapper = mountPage()
    await flush()
    await openForm(wrapper)
    await flush()

    await wrapper.find('[data-testid="agent-form-subdir"]').setValue('/x/hermes/subproj')
    await flush()
    expect(listResumableSessions).toHaveBeenLastCalledWith('ag-1', '/x/hermes/subproj')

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
    await openForm(wrapper)
    await flush(8)

    const subdir = wrapper.find('[data-testid="agent-form-subdir"]')
    expect(subdir.findAll('option'), '失败降级为只有根目录本身').toHaveLength(1)
    await wrapper.find('[data-testid="agent-form-text"]').setValue('根目录照常创建')
    await wrapper.find('[data-testid="agent-form-submit"]').trigger('click')
    await flush(8)
    expect(createAgentSession).toHaveBeenCalledWith({
      agent_id: 'ag-1',
      folder: '/x/hermes',
      text: '根目录照常创建',
    })
    expect(toastTexts().some((text) => text.includes('代理未响应')), '列举失败要可见').toBe(true)
  })
})

describe('可续开列表（票 05，ADR-0014；行可读性票 16）', () => {
  it('标题是首条消息摘要（去 UUID 化），副行“短标识 · 相对时间”', async () => {
    listResumableSessions.mockResolvedValue([
      resumableRow({ summary: '改到一半的迁移脚本' }),
      resumableRow({ session_id: '99aabbcc-1122-4334-8556-a7b8c9d0e1f2', summary: '', display_name: '', created_at: '' }),
    ])
    const wrapper = mountPage()
    await flush()

    const block = wrapper.find('[data-testid="agent-resumable"]')
    expect(block.exists(), '面板内要有可续开区块').toBe(true)
    expect(wrapper.findAll('[data-testid="agent-resumable-item"]')).toHaveLength(2)

    const first = resumableItemOf(wrapper, '改到一半的迁移脚本')
    expect(first.find('[data-testid="agent-resume-title"]').text()).toBe('改到一半的迁移脚本')
    // 副行与分组列表行同语言：短标识（8 hex）· 相对时间。
    expect(first.find('[data-testid="agent-resume-key"]').text()).toBe('a1b2c3d4')
    expect(first.find('[data-testid="agent-resume-time"]').text()).toContain('分钟前')

    // 摘要与索引名都缺：标题回退短标识，UUID 不再作为标题；缺时间不给。
    const bare = resumableItemOf(wrapper, '99aabbcc')
    expect(bare.find('[data-testid="agent-resume-title"]').text()).toBe('99aabbcc')
    expect(bare.find('[data-testid="agent-resume-time"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="agent-resume"]')).toHaveLength(2)
  })

  it('分叉标记（仅本地交互会话）挂在标题行', async () => {
    listResumableSessions.mockResolvedValue([
      resumableRow({ interactive: true, summary: '改到一半的迁移脚本' }),
      resumableRow({ interactive: false, summary: '代理跑过的任务' }),
    ])
    const wrapper = mountPage()
    await flush()

    expect(resumableItemOf(wrapper, '改到一半的迁移脚本').find('[data-testid="agent-resume-fork"]').text(), '交互会话要带分叉标记').toContain('将分叉')
    expect(resumableItemOf(wrapper, '代理跑过的任务').find('[data-testid="agent-resume-fork"]').exists(), '代理会话原地续开，没有分叉标记').toBe(false)
  })

  it('归属目录只留末段，title 提示完整路径；缺目录不渲染（票 13/16）', async () => {
    listResumableSessions.mockResolvedValue([
      resumableRow({ summary: '深层会话', folder: '/x/hermes/subtree/deep' }),
      resumableRow({ session_id: 'b2c3d4e5-f6a7-4b8c-9d0e-1f2a3b4c5d6e', summary: '旧会话', folder: '' }),
    ])
    const wrapper = mountPage()
    await flush()

    const deep = resumableItemOf(wrapper, '深层会话')
    expect(deep.find('[data-testid="agent-resume-folder"]').text()).toBe('deep')
    expect(deep.find('[data-testid="agent-resume-folder"]').attributes('title')).toBe('/x/hermes/subtree/deep')
    expect(resumableItemOf(wrapper, '旧会话').find('[data-testid="agent-resume-folder"]').exists()).toBe(false)
  })

  it('继续按钮按 interactive 传 fork，跳返回会话的对话页签', async () => {
    listResumableSessions.mockResolvedValue([
      resumableRow({ session_id: 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d', interactive: true }),
      resumableRow({ session_id: '99aabbcc-1122-4334-8556-a7b8c9d0e1f2', interactive: false }),
    ])
    const wrapper = mountPage()
    await flush()

    const buttons = wrapper.findAll('[data-testid="agent-resume"]')
    await buttons[0]!.trigger('click')
    await flush()
    expect(resumeAgentSession).toHaveBeenLastCalledWith('ag-1', 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d', true)
    expect(pushMock).toHaveBeenLastCalledWith('/chat/cs-res')

    await buttons[1]!.trigger('click')
    await flush()
    expect(resumeAgentSession).toHaveBeenLastCalledWith('ag-1', '99aabbcc-1122-4334-8556-a7b8c9d0e1f2', false)
  })

  it('没有可续开的会话时显示空态文案', async () => {
    listResumableSessions.mockResolvedValue([])
    const wrapper = mountPage()
    await flush()
    const empty = wrapper.find('[data-testid="agent-resumable-empty"]')
    expect(empty.exists(), '可续开为空要有空态').toBe(true)
    expect(empty.text()).toBe('没有可续开的会话')
  })
})

describe('会话行远程标记（票 05）', () => {
  it('source=agent 的行带“远程”chip，hook 行没有', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({ id: 'sess-a', display_name: '远程任务', source: 'agent' }),
      sessionRow({ id: 'sess-b', display_name: '本地任务' }),
    ])
    const wrapper = mountPage()
    await flush()

    // 票 16 起列表是工作台分组组件，行的远程 chip 挂 chat-session-remote。
    const rows = wrapper.findAll('[data-testid="chat-session-item"]')
    const remote = rows.find((node) => node.text().includes('远程任务'))
    expect(remote, '要有远程任务的行').toBeDefined()
    expect(remote!.find('[data-testid="chat-session-remote"]').text()).toBe('远程')
    const local = rows.find((node) => node.text().includes('本地任务'))
    expect(local, '要有本地任务的行').toBeDefined()
    expect(local!.find('[data-testid="chat-session-remote"]').exists(), '缺省 source=hook 不渲染远程标记').toBe(false)
  })
})
