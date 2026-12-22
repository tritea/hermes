// 票 73 布局约束：跟随状态行（“电脑上的窗口：刚刚有更新”）不再插在
// 对话页消息流顶部（避免顶动内容）；票 64 的跟随功能本身（消息过滤/展示）
// 不动，有本机窗口消息时消息照常渲染，只是不出现顶部状态条。
import { beforeEach, describe, expect, it, vi } from 'vitest'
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

async function flushReal(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await new Promise((resolve) => setTimeout(resolve, 0))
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

describe('跟随状态条不再出现在消息流顶部（票 73）', () => {
  it('有本机窗口消息：不渲染 chat-follow-status，消息照常渲染且消息流是消息区第一个子元素', async () => {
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

    expect(wrapper.find('[data-testid="chat-follow-status"]').exists()).toBe(false)
    const body = wrapper.find('[data-testid="chat-body"]')
    expect(body.element.firstElementChild?.getAttribute('data-testid')).toBe('chat-stream')
    const col = wrapper.find('.session-chat__col')
    expect(col.element.firstElementChild?.getAttribute('data-testid')).toBe('chat-message')
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(2)
  })

  it('没有本机窗口消息：同样没有顶部状态条，消息流照常', async () => {
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1), messageRow(2)]))
    const wrapper = mountPanel()
    await flushReal()

    expect(wrapper.find('[data-testid="chat-follow-status"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(2)
  })
})
