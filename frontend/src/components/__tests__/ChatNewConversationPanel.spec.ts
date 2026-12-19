// 新对话面板用例（remote-agent 票 45，spec 决策 51）：选助手 → 选文件夹
// （根展开取分页子目录）→ 第一条消息 → 创建；签名要求（未配对）时禁用
// 并提示；服务端错误消息 toast。端点在测试里 mock，签名判定用替身（真实现
// 依赖本机配对存储，与面板行为无关）。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import type { AgentDirPage, AgentProxy } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import ChatNewConversationPanel from '@/components/ChatNewConversationPanel.vue'
import { CHAT_MODEL_MEMORY_KEY, readChatModelMemory } from '@/components/chatModelMemory'
import { mountWithApp } from '@/test-utils/mount'
import { ApiError } from '@/api/client'

const showToastMock = vi.hoisted(() => vi.fn())
vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock }
})

// 签名判定替身：blocked 由用例拨动（真实现读本机配对记录）。
const signingState = vi.hoisted(() => ({
  value: { proxyFP: '', requireSigned: '', paired: false, blocked: false, needsHTTPS: false },
}))
vi.mock('@/security/sessionSigning', () => ({
  UNSIGNED_STATE: { proxyFP: '', requireSigned: '', paired: false, blocked: false, needsHTTPS: false },
  proxySigningStateOf: vi.fn(() => Promise.resolve(signingState.value)),
  commandAuth: vi.fn(() => Promise.resolve(undefined)),
}))

vi.mock('@/api/endpoints', () => ({
  AGENT_PAGE_LIMIT: 50,
  listAgentDirs: vi.fn(),
  createAgentSession: vi.fn(),
}))

const listAgentDirs = vi.mocked(endpoints.listAgentDirs)
const createAgentSession = vi.mocked(endpoints.createAgentSession)

async function flush(times = 5): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function proxyRow(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return { agent_id: 'ag-1', name: '工作机', online: true, folders: ['/x/hermes', '/y/blog'], running_sessions: 0, ...overrides }
}

const EFFORTS = ['low', 'medium', 'high', 'max']

function offeredModels(): Array<{ id: string; label: string }> {
  return [
    { id: 'default', label: '默认（当前：claude-sonnet-4-6）' },
    { id: 'sonnet', label: 'claude-sonnet-4-6' },
    { id: 'opus', label: 'claude-opus-4-5' },
  ]
}

function dirsPage(items: Array<{ name: string; path: string }>, total = items.length, offset = 0): AgentDirPage {
  return { items, total, offset, limit: 50 }
}

function mountPanel(agents: AgentProxy[] = [proxyRow()]): VueWrapper {
  return mountWithApp(ChatNewConversationPanel, { props: { open: true, agents } }) as VueWrapper
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  showToastMock.mockReset()
  listAgentDirs.mockReset()
  createAgentSession.mockReset()
  signingState.value = { proxyFP: '', requireSigned: '', paired: false, blocked: false, needsHTTPS: false }
  listAgentDirs.mockResolvedValue(dirsPage([]))
  createAgentSession.mockResolvedValue({ claude_session_id: 'cs-new' })
  window.localStorage.removeItem(CHAT_MODEL_MEMORY_KEY)
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('ChatNewConversationPanel（票 45）', () => {
  it('根文件夹来自助手；点根取分页子目录（offset=0、limit=50），选中子目录即用它创建', async () => {
    listAgentDirs
      .mockResolvedValueOnce(dirsPage([{ name: 'subproj', path: '/x/hermes/subproj' }], 1))
    const wrapper = mountPanel()
    await flush()

    const roots = wrapper.findAll('[data-testid="chat-new-root"]')
    expect(roots.map((node) => node.attributes('data-path'))).toEqual(['/x/hermes', '/y/blog'])
    await roots[0]!.trigger('click')
    await flush()
    expect(listAgentDirs).toHaveBeenCalledWith('ag-1', '/x/hermes', { offset: 0, limit: 50 })

    const dir = wrapper.find('[data-testid="chat-new-dir"]')
    expect(dir.text()).toBe('subproj')
    await dir.trigger('click')
    await wrapper.find('[data-testid="chat-new-text"]').setValue('在子目录里跑一轮')
    await wrapper.find('[data-testid="chat-new-submit"]').trigger('click')
    await flush(8)

    expect(createAgentSession).toHaveBeenCalledWith({
      agent_id: 'ag-1',
      folder: '/x/hermes/subproj',
      text: '在子目录里跑一轮',
      auth: undefined,
    })
    expect(wrapper.emitted('created')?.[0]).toEqual(['cs-new'])
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('子目录超过一页：给“更”，按已取条数续取', async () => {
    const first = Array.from({ length: 50 }, (_, i) => ({ name: `d${i}`, path: `/x/hermes/d${i}` }))
    listAgentDirs
      .mockResolvedValueOnce(dirsPage(first, 52, 0))
      .mockResolvedValueOnce(dirsPage([{ name: 'last', path: '/x/hermes/last' }], 52, 50))
    const wrapper = mountPanel()
    await flush()
    await wrapper.findAll('[data-testid="chat-new-root"]')[0]!.trigger('click')
    await flush()
    await wrapper.find('[data-testid="chat-new-more"]').trigger('click')
    await flush()
    expect(listAgentDirs).toHaveBeenLastCalledWith('ag-1', '/x/hermes', { offset: 50, limit: 50 })
    expect(wrapper.findAll('[data-testid="chat-new-dir"]').length).toBe(51)
  })

  it('签名要求未满足：显示提示并禁用创建，不发请求', async () => {
    signingState.value = { proxyFP: 'fp', requireSigned: 'all', paired: false, blocked: true, needsHTTPS: false }
    const wrapper = mountPanel()
    await flush()
    expect(wrapper.find('[data-testid="chat-new-signing"]').text()).toContain('配对')
    await wrapper.find('[data-testid="chat-new-text"]').setValue('发不出去')
    expect(wrapper.find('[data-testid="chat-new-submit"]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-testid="chat-new-submit"]').trigger('click')
    await flush()
    expect(createAgentSession).not.toHaveBeenCalled()
  })

  it('多个助手：下拉可切换，文件夹选项跟随换人', async () => {
    const wrapper = mountPanel([proxyRow(), proxyRow({ agent_id: 'ag-2', name: '备用机', folders: ['/z/other'] })])
    await flush()
    const select = wrapper.find<HTMLSelectElement>('[data-testid="chat-new-agent"]')
    expect(select.findAll('option').map((option) => option.element.value)).toEqual(['ag-1', 'ag-2'])
    await select.setValue('ag-2')
    await flush()
    expect(wrapper.findAll('[data-testid="chat-new-root"]').map((node) => node.attributes('data-path'))).toEqual(['/z/other'])
  })

  // —— 票 58：模型与推理强度 ——

  it('助手没有清单（老远程助手）：不渲染两个下拉，请求体不带新字段', async () => {
    const wrapper = mountPanel()
    await flush()
    expect(wrapper.find('[data-testid="chat-new-model"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-new-effort"]').exists()).toBe(false)

    await wrapper.find('[data-testid="chat-new-text"]').setValue('照旧')
    await wrapper.find('[data-testid="chat-new-submit"]').trigger('click')
    await flush(8)
    expect(createAgentSession).toHaveBeenCalledWith({
      agent_id: 'ag-1',
      folder: '/x/hermes',
      text: '照旧',
      auth: undefined,
    })
  })

  it('有清单：两个下拉出现（初值取助手缺省），选择随创建请求发出并写入记忆', async () => {
    const wrapper = mountPanel([proxyRow({ models: offeredModels(), efforts: EFFORTS, default_model: 'sonnet', default_effort: 'medium' })])
    await flush()

    const modelSelect = wrapper.find<HTMLSelectElement>('[data-testid="chat-new-model"]')
    const effortSelect = wrapper.find<HTMLSelectElement>('[data-testid="chat-new-effort"]')
    expect(modelSelect.exists()).toBe(true)
    expect(modelSelect.element.value).toBe('sonnet')
    expect(effortSelect.element.value).toBe('medium')
    expect(modelSelect.findAll('option').map((o) => o.element.value)).toEqual(['default', 'sonnet', 'opus'])
    expect(effortSelect.findAll('option').map((o) => o.element.value)).toEqual(['', 'low', 'medium', 'high', 'max'])

    await modelSelect.setValue('opus')
    await effortSelect.setValue('high')
    await wrapper.find('[data-testid="chat-new-text"]').setValue('用便宜的模型')
    await wrapper.find('[data-testid="chat-new-submit"]').trigger('click')
    await flush(8)

    expect(createAgentSession).toHaveBeenCalledWith({
      agent_id: 'ag-1',
      folder: '/x/hermes',
      text: '用便宜的模型',
      model: 'opus',
      effort: 'high',
      auth: undefined,
    })
    expect(readChatModelMemory(window.localStorage, 'ag-1')).toEqual({ model: 'opus', effort: 'high' })
  })

  it('清单没上报 default 项：“默认”仍固定为第一项且可选', async () => {
    const withoutDefault = offeredModels().filter((item) => item.id !== 'default')
    const wrapper = mountPanel([proxyRow({ models: withoutDefault, efforts: EFFORTS, default_model: '', default_effort: '' })])
    await flush()

    const select = wrapper.find<HTMLSelectElement>('[data-testid="chat-new-model"]')
    expect(select.findAll('option').map((o) => o.element.value)).toEqual(['default', 'sonnet', 'opus'])
    expect(select.findAll('option')[0]!.text()).toBe('默认')
    expect(select.element.value).toBe('default')
  })

  it('记忆优先；记忆里的 id 不在清单时回退助手缺省', async () => {
    window.localStorage.setItem(
      CHAT_MODEL_MEMORY_KEY,
      JSON.stringify({ 'ag-1': { model: 'opus', effort: 'low' } }),
    )
    const remembered = mountPanel([proxyRow({ models: offeredModels(), efforts: EFFORTS, default_model: 'sonnet', default_effort: 'medium' })])
    await flush()
    expect(remembered.find<HTMLSelectElement>('[data-testid="chat-new-model"]').element.value).toBe('opus')
    expect(remembered.find<HTMLSelectElement>('[data-testid="chat-new-effort"]').element.value).toBe('low')

    remembered.unmount()
    window.localStorage.setItem(
      CHAT_MODEL_MEMORY_KEY,
      JSON.stringify({ 'ag-1': { model: 'gone', effort: 'ultra' } }),
    )
    const fallback = mountPanel([proxyRow({ models: offeredModels(), efforts: EFFORTS, default_model: 'sonnet', default_effort: 'medium' })])
    await flush()
    expect(fallback.find<HTMLSelectElement>('[data-testid="chat-new-model"]').element.value).toBe('sonnet')
    expect(fallback.find<HTMLSelectElement>('[data-testid="chat-new-effort"]').element.value).toBe('medium')
  })

  it('选“默认”且强度不指定：model/effort 都不出现（空 = 用助手配置的默认）', async () => {
    const wrapper = mountPanel([proxyRow({ models: offeredModels(), efforts: EFFORTS, default_model: '', default_effort: '' })])
    await flush()
    await wrapper.find('[data-testid="chat-new-model"]').setValue('default')
    await wrapper.find('[data-testid="chat-new-effort"]').setValue('')
    await wrapper.find('[data-testid="chat-new-text"]').setValue('默认跑')
    await wrapper.find('[data-testid="chat-new-submit"]').trigger('click')
    await flush(8)

    expect(createAgentSession).toHaveBeenCalledWith({
      agent_id: 'ag-1',
      folder: '/x/hermes',
      text: '默认跑',
      auth: undefined,
    })
    // 记忆仍保留界面选择，下次打开还在“默认”。
    expect(readChatModelMemory(window.localStorage, 'ag-1')).toEqual({ model: 'default', effort: '' })
  })

  it('创建失败：toast 服务端消息，不上抛', async () => {
    createAgentSession.mockRejectedValue(new ApiError(409, 'agent_offline', '助手离线，等它上线再试'))
    const wrapper = mountPanel()
    await flush()
    await wrapper.find('[data-testid="chat-new-text"]').setValue('试一下')
    await wrapper.find('[data-testid="chat-new-submit"]').trigger('click')
    await flush(8)
    expect(showToastMock).toHaveBeenCalledWith('助手离线，等它上线再试')
    expect(wrapper.emitted('created')).toBeUndefined()
  })
})