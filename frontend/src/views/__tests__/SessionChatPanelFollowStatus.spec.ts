// 跟随状态行的面板接线用例（票 64，方案 E）：有本机窗口消息时对话区顶部
// 出现状态行（在消息流之前）；每 30 秒刷新一次相对时间（30 秒档先走一格，
// 60 秒处从“刚刚”翻到分钟档）；组件卸载清掉定时器；没有本机窗口消息时
// 不渲染。端点 mock 与挂载方式同 SessionChatPanelLocalWindow.spec.ts。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { AgentMessage, MessagesPage } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

vi.mock('@/api/endpoints', () => ({
  listSessionMessages: vi.fn(),
  sendSessionMessage: vi.fn(),
  getSettings: vi.fn(),
  listRequestsHistory: vi.fn(),
  getRequestDetail: vi.fn(),
  submitDecision: vi.fn(),
}))

const listSessionMessages = vi.mocked(endpoints.listSessionMessages)
const getSettings = vi.mocked(endpoints.getSettings)
const listRequestsHistory = vi.mocked(endpoints.listRequestsHistory)

// flushReal 用真实定时器排空挂载后的首拉（假定时器用 flushFake）。
async function flushReal(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

// flushFake 在假定时器下推进零毫秒并排空微任务链（首拉已改走 mock 的
// Promise，零毫秒推进足够等它落定）。
async function flushFake(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.advanceTimersByTimeAsync(0)
  }
}

function messageRow(seq: number, overrides: Partial<AgentMessage> = {}): AgentMessage {
  return {
    seq,
    role: 'user',
    content_type: 'text',
    text: `消息-${seq}`,
    created_at: '2026-01-02T00:00:00Z',
    ...overrides,
  }
}

function pageOf(messages: AgentMessage[]): MessagesPage {
  return { messages, has_more: false }
}

function mountPanel(): VueWrapper {
  return mountWithApp(SessionChatPanel, { props: { sessionID: 'sess-1', running: false } }) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  listSessionMessages.mockReset()
  getSettings.mockResolvedValue({ instruction_templates: [], deny_on_timeout: true } as never)
  listRequestsHistory.mockResolvedValue({ items: [], total: 0 })
})

afterEach(() => {
  vi.useRealTimers()
})

describe('跟随状态行的面板接线（票 64）', () => {
  it('有本机窗口消息：状态行渲染在消息流之前（对话区顶部），文案是“刚刚”', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([
        messageRow(1, {
          role: 'user',
          text: '旧窗口的提问',
          origin: 'local_window',
          created_at: new Date(Date.now() - 10_000).toISOString(),
        }),
        messageRow(2, { role: 'assistant', text: '网页的回答' }),
      ]),
    )
    const wrapper = mountPanel()
    await flushReal()

    const status = wrapper.find('[data-testid="chat-follow-status"]')
    expect(status.exists(), '本机窗口消息在场时状态行渲染').toBe(true)
    expect(status.text()).toBe('电脑上的窗口：刚刚有更新')
    // 状态行在消息流之前：落在真实的兄弟顺序上，不只是“两处都在”。
    const children = Array.from(wrapper.find('[data-testid="chat-body"]').element.children)
    const indexOf = (testid: string): number => children.findIndex((el) => el.getAttribute('data-testid') === testid)
    expect(indexOf('chat-follow-status')).toBeGreaterThanOrEqual(0)
    expect(indexOf('chat-follow-status')).toBeLessThan(indexOf('chat-stream'))
  })

  it('没有本机窗口消息：状态行不渲染，消息流照常', async () => {
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1), messageRow(2)]))
    const wrapper = mountPanel()
    await flushReal()

    expect(wrapper.find('[data-testid="chat-follow-status"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(2)
  })

  it('每 30 秒刷新相对时间：60 秒处从“刚刚”翻到“1 分钟前”', async () => {
    vi.useFakeTimers()
    listSessionMessages.mockResolvedValue(
      pageOf([messageRow(1, { origin: 'local_window', created_at: new Date(Date.now() - 10_000).toISOString() })]),
    )
    const wrapper = mountPanel()
    await flushFake()

    const statusText = (): string => wrapper.find('[data-testid="chat-follow-status"]').text()
    expect(statusText()).toBe('电脑上的窗口：刚刚有更新')

    // 第一格（30 秒）：总时长 40 秒，仍在“刚刚”档。
    await vi.advanceTimersByTimeAsync(30_000)
    await wrapper.vm.$nextTick()
    expect(statusText()).toBe('电脑上的窗口：刚刚有更新')

    // 第二格（60 秒）：总时长 70 秒，翻到分钟档。
    await vi.advanceTimersByTimeAsync(30_000)
    await wrapper.vm.$nextTick()
    expect(statusText()).toBe('电脑上的窗口：1 分钟前有更新')
  })

  it('组件卸载清掉刷新定时器', async () => {
    vi.useFakeTimers()
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flushFake()

    const before = vi.getTimerCount()
    expect(before, '挂载后刷新定时器在场').toBeGreaterThan(0)
    wrapper.unmount()
    expect(vi.getTimerCount(), '卸载后定时器被清掉').toBe(before - 1)
  })
})
