// 对话头部模型芯片（票 58，计划 §4.2）：有清单才出现；标签取自清单；
// 点开选择 → POST /sessions/{id}/model（签名载荷绑会话行）；在途禁用确定；
// 失败按白话原因 toast（含 unknown_frame / model_not_allowed）；运行中切换
// 成功给“下一轮生效”。端点与签名判定都用替身，聚焦组件行为。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, type VueWrapper } from '@vue/test-utils'
import { ApiError } from '@/api/client'
import type { AgentProxy, SessionDetail } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import ChatModelSwitch from '@/components/ChatModelSwitch.vue'
import { CHAT_MODEL_MEMORY_KEY, readChatModelMemory } from '@/components/chatModelMemory'
import { mountWithApp } from '@/test-utils/mount'
import type { ProxySigningState } from '@/security/sessionSigning'

const showToastMock = vi.hoisted(() => vi.fn())
vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock }
})

vi.mock('@/api/endpoints', () => ({
  switchSessionModel: vi.fn(),
}))

vi.mock('@/security/sessionSigning', () => ({
  commandAuth: vi.fn(() => Promise.resolve(undefined)),
}))

const switchSessionModel = vi.mocked(endpoints.switchSessionModel)

const UNSIGNED: ProxySigningState = {
  proxyFP: '',
  requireSigned: '',
  paired: false,
  blocked: false,
  needsHTTPS: false,
}

function proxyRow(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return {
    agent_id: 'ag-1',
    name: '工作机',
    online: true,
    folders: ['/x/hermes'],
    running_sessions: 0,
    models: [
      { id: 'default', label: '默认（当前：claude-sonnet-4-6）' },
      { id: 'sonnet', label: 'claude-sonnet-4-6' },
      { id: 'opus', label: 'claude-opus-4-5' },
    ],
    efforts: ['low', 'medium', 'high', 'max'],
    default_model: 'sonnet',
    default_effort: 'medium',
    ...overrides,
  }
}

function sessionDetail(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    id: 'sess-a',
    state: 'running',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    source: 'agent',
    model: 'sonnet',
    effort: 'high',
    queued_instructions: 0,
    ...overrides,
  }
}

async function flush(times = 6): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function deferred<T>(): {
  promise: Promise<T>
  resolve: (value: T) => void
  reject: (reason: unknown) => void
} {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

// 弹层 Teleport 到 body：断言与交互都要在 body 上找（组件根节点不含它）。
function bodyFind(selector: string): DOMWrapper<Element> {
  const el = document.body.querySelector(selector)
  if (el === null) throw new Error(`missing in body: ${selector}`)
  return new DOMWrapper(el as Element)
}

function bodyAll(selector: string): DOMWrapper<Element>[] {
  return Array.from(document.body.querySelectorAll(selector)).map((el) => new DOMWrapper(el as Element))
}

function dialogExists(): boolean {
  return document.body.querySelector('[data-testid="chat-model-dialog"]') !== null
}

function mountChip(overrides: {
  proxy?: AgentProxy | undefined
  session?: SessionDetail | null
  switching?: boolean
  running?: boolean
} = {}): VueWrapper {
  return mountWithApp(ChatModelSwitch, {
    props: {
      proxy: overrides.proxy === undefined ? proxyRow() : overrides.proxy,
      session: overrides.session === undefined ? sessionDetail() : overrides.session,
      signing: UNSIGNED,
      switching: overrides.switching ?? false,
      running: overrides.running ?? true,
    },
  }) as VueWrapper
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  showToastMock.mockReset()
  switchSessionModel.mockReset()
  switchSessionModel.mockResolvedValue(sessionDetail({ model: 'opus', effort: 'low' }))
  window.localStorage.removeItem(CHAT_MODEL_MEMORY_KEY)
})

describe('ChatModelSwitch（票 58）', () => {
  it('没有清单（老远程助手）：芯片不渲染', async () => {
    const wrapper = mountChip({ proxy: proxyRow({ models: [] }) })
    await flush()
    expect(wrapper.find('[data-testid="chat-model-chip"]').exists()).toBe(false)
  })

  it('芯片显示当前模型的清单标签，并可打开面板', async () => {
    const wrapper = mountChip()
    await flush()
    const chip = wrapper.find('[data-testid="chat-model-chip"]')
    expect(chip.exists()).toBe(true)
    expect(chip.text()).toContain('claude-sonnet-4-6')
    expect(chip.attributes('aria-haspopup')).toBe('dialog')
    expect(chip.attributes('aria-expanded')).toBe('false')

    await chip.trigger('click')
    expect(chip.attributes('aria-expanded')).toBe('true')
    expect(dialogExists()).toBe(true)
    // 单选式选项：模型按清单顺序，推理强度先给“默认（不指定）”。
    expect(bodyAll('[data-testid="chat-model-option"]').map((n) => n.attributes('data-model-id'))).toEqual([
      'default',
      'sonnet',
      'opus',
    ])
    expect(bodyAll('[data-testid="chat-effort-option"]').map((n) => n.attributes('data-effort'))).toEqual([
      '',
      'low',
      'medium',
      'high',
      'max',
    ])
  })

  it('清单没上报 default 项：面板第一项仍是“默认”', async () => {
    const withoutDefault = proxyRow({
      models: [
        { id: 'sonnet', label: 'claude-sonnet-4-6' },
        { id: 'opus', label: 'claude-opus-4-5' },
      ],
    })
    const wrapper = mountChip({ proxy: withoutDefault })
    await flush()
    await wrapper.find('[data-testid="chat-model-chip"]').trigger('click')

    const options = bodyAll('[data-testid="chat-model-option"]')
    expect(options.map((n) => n.attributes('data-model-id'))).toEqual(['default', 'sonnet', 'opus'])
    expect(options[0]!.text()).toBe('默认')
  })

  it('选择后确定：调切换端点（model/effort），成功后写本机记忆并关闭', async () => {
    const wrapper = mountChip()
    await flush()
    await wrapper.find('[data-testid="chat-model-chip"]').trigger('click')
    await bodyFind('[data-testid="chat-model-option"][data-model-id="opus"]').trigger('click')
    await bodyFind('[data-testid="chat-effort-option"][data-effort="low"]').trigger('click')
    await bodyFind('[data-testid="chat-model-confirm"]').trigger('click')
    await flush()

    expect(switchSessionModel).toHaveBeenCalledWith('sess-a', { model: 'opus', effort: 'low' })
    expect(wrapper.emitted('switching')).toEqual([[true], [false]])
    expect(wrapper.emitted('switched')?.[0]?.[0]).toMatchObject({ model: 'opus', effort: 'low' })
    expect(dialogExists()).toBe(false)
    expect(readChatModelMemory(window.localStorage, 'ag-1')).toEqual({ model: 'opus', effort: 'low' })
    // 成功回应已把当前标签换成新模型。
    expect(wrapper.find('[data-testid="chat-model-chip"]').text()).toContain('claude-opus-4-5')
  })

  it('选“默认”：切换请求不带 model/effort；记忆保留界面选择', async () => {
    switchSessionModel.mockResolvedValueOnce(sessionDetail({ model: '', effort: '' }))
    const wrapper = mountChip()
    await flush()
    await wrapper.find('[data-testid="chat-model-chip"]').trigger('click')
    await bodyFind('[data-testid="chat-model-option"][data-model-id="default"]').trigger('click')
    await bodyFind('[data-testid="chat-effort-option"][data-effort=""]').trigger('click')
    await bodyFind('[data-testid="chat-model-confirm"]').trigger('click')
    await flush()

    expect(switchSessionModel).toHaveBeenCalledWith('sess-a', {})
    expect(readChatModelMemory(window.localStorage, 'ag-1')).toEqual({ model: 'default', effort: '' })
  })

  it('切换在途：确定键禁用，结束后恢复', async () => {
    const pending = deferred<SessionDetail>()
    switchSessionModel.mockReturnValue(pending.promise)
    const wrapper = mountChip()
    await flush()
    await wrapper.find('[data-testid="chat-model-chip"]').trigger('click')
    await bodyFind('[data-testid="chat-model-confirm"]').trigger('click')
    await flush()

    expect(switchSessionModel).toHaveBeenCalledTimes(1)
    expect(bodyFind('[data-testid="chat-model-confirm"]').attributes('disabled')).toBeDefined()

    pending.resolve(sessionDetail({ model: 'default', effort: '' }))
    await flush()
    expect(dialogExists()).toBe(false)
  })

  it('运行中切换成功：芯片旁注“下一轮生效”，这一轮结束后消失', async () => {
    const wrapper = mountChip({ running: true })
    await flush()
    expect(wrapper.find('[data-testid="chat-model-next-turn"]').exists()).toBe(false)

    await wrapper.find('[data-testid="chat-model-chip"]').trigger('click')
    await bodyFind('[data-testid="chat-model-confirm"]').trigger('click')
    await flush()

    const note = wrapper.find('[data-testid="chat-model-next-turn"]')
    expect(note.exists()).toBe(true)
    expect(note.text()).toBe('下一轮生效')

    await wrapper.setProps({ running: false })
    await flush()
    expect(wrapper.find('[data-testid="chat-model-next-turn"]').exists()).toBe(false)
  })

  it('unknown_frame：提示先更新这台电脑上的远程助手（不当作错误弹窗）', async () => {
    switchSessionModel.mockRejectedValue(new ApiError(409, 'unknown_frame', 'unknown frame'))
    const wrapper = mountChip()
    await flush()
    await wrapper.find('[data-testid="chat-model-chip"]').trigger('click')
    await bodyFind('[data-testid="chat-model-confirm"]').trigger('click')
    await flush()

    expect(showToastMock).toHaveBeenCalledWith('请先更新这台电脑上的远程助手，再切换模型')
    expect(dialogExists()).toBe(true)
  })

  it('model_not_allowed：白话说明这台电脑现在不能用这个模型', async () => {
    switchSessionModel.mockRejectedValue(new ApiError(409, 'model_not_allowed', 'not allowed'))
    const wrapper = mountChip()
    await flush()
    await wrapper.find('[data-testid="chat-model-chip"]').trigger('click')
    await bodyFind('[data-testid="chat-model-confirm"]').trigger('click')
    await flush()

    expect(showToastMock).toHaveBeenCalledWith('这台电脑现在不能用这个模型，请在对话头部换一个')
  })

  it('其他失败：给服务端消息；没有消息时给“切换没成功”', async () => {
    switchSessionModel.mockRejectedValueOnce(new ApiError(504, 'agent_offline', '电脑没有回应，请稍后再试'))
    const wrapper = mountChip()
    await flush()
    await wrapper.find('[data-testid="chat-model-chip"]').trigger('click')
    await bodyFind('[data-testid="chat-model-confirm"]').trigger('click')
    await flush()
    expect(showToastMock).toHaveBeenLastCalledWith('电脑没有回应，请稍后再试')

    switchSessionModel.mockRejectedValueOnce(new ApiError(500, 'internal', ''))
    await bodyFind('[data-testid="chat-model-confirm"]').trigger('click')
    await flush()
    expect(showToastMock).toHaveBeenLastCalledWith('切换没成功，请重试')
  })

  it('离线且有取值：保留芯片但禁用并提示；离线且从未上报清单：不渲染', async () => {
    const offline = mountChip({ proxy: proxyRow({ online: false }) })
    await flush()
    const chip = offline.find('[data-testid="chat-model-chip"]')
    expect(chip.exists()).toBe(true)
    expect(chip.text()).toContain('claude-sonnet-4-6')
    expect(chip.attributes('aria-disabled')).toBe('true')
    await chip.trigger('click')
    expect(showToastMock).toHaveBeenCalledWith('远程助手不在线，暂时不能切换')
    expect(dialogExists()).toBe(false)

    // 没有清单的离线助手：回到今天的头部（不渲染）。
    const noList = mountChip({ proxy: proxyRow({ online: false, models: [] }) })
    await flush()
    expect(noList.find('[data-testid="chat-model-chip"]').exists()).toBe(false)

    // 离线且这段对话没有取值：也不渲染。
    const noChoice = mountChip({ proxy: proxyRow({ online: false }), session: sessionDetail({ model: '', effort: '' }) })
    await flush()
    expect(noChoice.find('[data-testid="chat-model-chip"]').exists()).toBe(false)
  })

  it('暂停：芯片禁用并说明原因', async () => {
    const paused = mountChip({ proxy: proxyRow({ paused: true }) })
    await flush()
    const chip = paused.find('[data-testid="chat-model-chip"]')
    expect(chip.attributes('aria-disabled')).toBe('true')
    await chip.trigger('click')
    expect(showToastMock).toHaveBeenCalledWith('远程助手已暂停')
    expect(dialogExists()).toBe(false)
  })

  it('Escape 关闭面板', async () => {
    const wrapper = mountChip()
    await flush()
    await wrapper.find('[data-testid="chat-model-chip"]').trigger('click')
    expect(dialogExists()).toBe(true)

    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flush()
    expect(dialogExists()).toBe(false)
  })
})