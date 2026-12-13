// 对话内停止键用例（remote-agent 票 21，spec 决策 33）：运行中的 composer
// 发送键位置切换为停止键（方块停止图标，claude code 同款）；点击调
// POST /sessions/{id}/interrupt（进程保留，只打断当前生成），乐观清掉
// “正在生成”指示、等状态事件收敛（running prop 转 false 后停止键消失、
// 发送键恢复）；停止请求失败 toast、指示恢复可重试；在途防重复提交；
// 非运行态只有发送键。端点全部 mock。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { mountWithApp } from '@/test-utils/mount'
import { ApiError } from '@/api/client'
import * as endpoints from '@/api/endpoints'

vi.mock('@/api/endpoints', () => ({
  listSessionMessages: vi.fn(),
  sendSessionMessage: vi.fn(),
  interruptSession: vi.fn(),
  getClaudeSession: vi.fn(),
  getSettings: vi.fn(),
  listInstructions: vi.fn(),
  createInstruction: vi.fn(),
  cancelInstruction: vi.fn(),
  listSessionEvents: vi.fn(),
  listRequests: vi.fn(),
  listRequestsHistory: vi.fn(),
  getRequestDetail: vi.fn(),
  submitDecision: vi.fn(),
  listNotices: vi.fn(),
  markNoticeRead: vi.fn(),
  endNoticeHold: vi.fn(),
}))

// vant 只替身 showToast（jsdom 里 toast 异步挂载，节点断言不稳）：失败
// 路径的断言落在调用上。
const showToastMock = vi.hoisted(() => vi.fn())

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock }
})

const listSessionMessages = vi.mocked(endpoints.listSessionMessages)
const getSettings = vi.mocked(endpoints.getSettings)
const listRequestsHistory = vi.mocked(endpoints.listRequestsHistory)
const getRequestDetail = vi.mocked(endpoints.getRequestDetail)
const interruptSession = vi.mocked(endpoints.interruptSession)

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function mountPanel(running = false): VueWrapper {
  return mountWithApp(SessionChatPanel, { props: { sessionID: 'sess-1', running } }) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  showToastMock.mockReset()
  listSessionMessages.mockReset()
  getSettings.mockReset()
  listRequestsHistory.mockReset()
  getRequestDetail.mockReset()
  interruptSession.mockReset()
  // 挂载路径的缺省回包：空消息流、无 pending 权限、deny 兜底开启。
  listSessionMessages.mockResolvedValue({ messages: [], has_more: false })
  getSettings.mockResolvedValue({ instruction_templates: [], deny_on_timeout: true } as never)
  listRequestsHistory.mockResolvedValue({ items: [], total: 0 })
  getRequestDetail.mockRejectedValue(new Error('no detail in this test'))
  interruptSession.mockResolvedValue(undefined)
})

describe('对话内停止键（票 21，spec 决策 33）', () => {
  it('非运行态：只有发送键，没有停止键', async () => {
    const wrapper = mountPanel(false)
    await flush()

    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(false)
  })

  it('运行态：发送键位置切换为停止键（带停止语义的 aria 标签）', async () => {
    const wrapper = mountPanel(true)
    await flush()

    const stop = wrapper.find('[data-testid="chat-stop"]')
    expect(stop.exists()).toBe(true)
    expect(stop.attributes('aria-label')).toBe('停止生成')
    // 停止图标是方块（claude code 同款视觉），不是文字按钮。
    expect(stop.find('.session-chat__stop-icon').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(false)
  })

  it('点击停止：调 POST interrupt，乐观清掉“正在生成”指示', async () => {
    const wrapper = mountPanel(true)
    await flush()
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(true)

    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    await flush()

    expect(interruptSession).toHaveBeenCalledTimes(1)
    expect(interruptSession).toHaveBeenCalledWith('sess-1')
    // 乐观收敛：不等状态事件，“正在生成”指示立刻消失。
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(false)
  })

  it('在途防重复提交：stopping 门内再点不重复调用', async () => {
    let release!: (v: void) => void
    interruptSession.mockImplementationOnce(() => new Promise<void>((resolve) => { release = resolve }))
    const wrapper = mountPanel(true)
    await flush()

    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    release()
    await flush()

    expect(interruptSession).toHaveBeenCalledTimes(1)
  })

  it('停止失败：toast 提示，“正在生成”指示恢复，可再次点击', async () => {
    interruptSession.mockRejectedValueOnce(new ApiError(409, 'agent_offline', '代理不在线'))
    const wrapper = mountPanel(true)
    await flush()

    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    await flush()

    expect(showToastMock).toHaveBeenCalledWith('代理不在线')
    // 失败恢复：指示回到 running 的真实状态，停止键仍在（可重试）。
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(true)

    interruptSession.mockResolvedValueOnce(undefined)
    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    await flush()
    expect(interruptSession).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(false)
  })

  it('停止失败且错误不带消息：回退通用失败文案', async () => {
    interruptSession.mockRejectedValueOnce(new Error('network down'))
    const wrapper = mountPanel(true)
    await flush()

    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    await flush()

    expect(showToastMock).toHaveBeenCalledWith('停止失败')
  })

  it('状态事件收敛：running 转 false 后停止键消失、发送键恢复', async () => {
    const wrapper = mountPanel(true)
    await flush()
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(true)

    // 轮次信号 → 父层详情刷新 → running prop 收敛（面板只看 prop）。
    await wrapper.setProps({ running: false })
    await flush()

    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(false)
  })

  it('ended：维持既有禁用发送形态，不出现停止键', async () => {
    const wrapper = mountWithApp(SessionChatPanel, { props: { sessionID: 'sess-1', running: false, ended: true } }) as VueWrapper
    await flush()

    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-ended"]').exists()).toBe(true)
  })
})
