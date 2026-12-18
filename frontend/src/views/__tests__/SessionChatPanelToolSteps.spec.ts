// 工具过程降噪的组件级用例（remote-agent 票 11，spec 决策 16）：工具调用
// 与结果渲染为弱化步骤行（不是正文气泡），结果行默认折叠一行、点击展开
// （展开走 MarkdownBody/renderMarkdown 消毒，XSS 面不变），普通正文气泡
// 不受影响。端点 mock 与挂载方式同 SessionChatPanel.spec.ts（拆分文件是
// 为不让既有 1200+ 行的 spec 再膨胀）。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { AgentMessage, MessagesPage, StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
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

async function flush(times = 4): Promise<void> {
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

// 一次带工具过程的回合：调用行（assistant）→ 结果行（user）→ 正文回答。
function toolTurnPage(): MessagesPage {
  return pageOf([
    messageRow(1, { role: 'user', text: '查一下今天的新闻' }),
    messageRow(2, { role: 'assistant', text: '调用工具 web_search_prime：search_query=今日新闻' }),
    messageRow(3, { role: 'user', text: '工具结果：4 条结果，首条：今日头条' }),
    messageRow(4, { role: 'assistant', text: '今天的头条是……' }),
  ])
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

describe('工具步骤行（票 11；票 55 起收进折叠条）', () => {
  // 票 55：相邻的工具步骤默认收成一条紧凑条（chat-tool-group），点开才
  // 看到每一步（chat-tool-step 的行解剖不变）。
  async function expandGroup(wrapper: VueWrapper): Promise<void> {
    await wrapper.find('[data-testid="chat-tool-group"]').trigger('click')
    await flush()
  }

  it('工具步骤默认收成一条折叠条；展开后调用与结果是步骤行（非气泡），普通正文仍走气泡', async () => {
    listSessionMessages.mockResolvedValue(toolTurnPage())
    const wrapper = mountPanel()
    await flush()

    // 折叠态：一条摘要条（步数只数调用，票 55 审查 ⑤ + 工具名），步骤行不在场。
    const group = wrapper.find('[data-testid="chat-tool-group"]')
    expect(group.exists()).toBe(true)
    expect(group.text()).toContain('已执行 1 步')
    expect(group.text()).toContain('web_search_prime')
    expect(group.attributes('aria-expanded')).toBe('false')
    expect(wrapper.findAll('[data-testid="chat-tool-step"]')).toHaveLength(0)

    await expandGroup(wrapper)

    const steps = wrapper.findAll('[data-testid="chat-tool-step"]')
    expect(steps).toHaveLength(2)
    // 调用行：短工具名 + 参数摘要。
    expect(steps[0]!.attributes('data-step-kind')).toBe('call')
    expect(steps[0]!.text()).toContain('web_search_prime')
    expect(steps[0]!.text()).toContain('search_query=今日新闻')
    // 结果行：折叠态展示一行摘要。
    expect(steps[1]!.attributes('data-step-kind')).toBe('result')
    expect(steps[1]!.text()).toContain('4 条结果，首条：今日头条')
    // 步骤行不是气泡：不含正文气泡节点，也不含流式/回显节点。
    for (const step of steps) {
      expect(step.find('.session-chat__bubble').exists()).toBe(false)
    }
    // 正文气泡不受影响：两条普通消息仍渲染为气泡行。
    const rows = wrapper.findAll('[data-testid="chat-message"]')
    expect(rows).toHaveLength(2)
    expect(rows[0]!.text()).toContain('查一下今天的新闻')
    expect(rows[1]!.text()).toContain('今天的头条是……')
  })

  it('折叠条可再收起；结果行默认折叠（不渲染正文 markdown），点击展开经 MarkdownBody 渲染，再点收起', async () => {
    listSessionMessages.mockResolvedValue(toolTurnPage())
    const wrapper = mountPanel()
    await flush()
    await expandGroup(wrapper)

    const result = () => wrapper.findAll('[data-testid="chat-tool-step"]')[1]!
    // 折叠态：不渲染 markdown 正文（折叠态不进消毒渲染通道）。
    expect(result().find('.markdown-body').exists()).toBe(false)
    const toggle = result().find('[data-testid="chat-tool-result-toggle"]')
    expect(toggle.attributes('aria-expanded')).toBe('false')

    // 展开：完整消息文本经 MarkdownBody 渲染（renderMarkdown 消毒）。
    await toggle.trigger('click')
    expect(result().find('[data-testid="chat-tool-result-toggle"]').attributes('aria-expanded')).toBe('true')
    const body = result().find('.markdown-body')
    expect(body.exists()).toBe(true)
    expect(body.text()).toContain('工具结果：4 条结果，首条：今日头条')

    // 再点收起：回到折叠态。
    await result().find('[data-testid="chat-tool-result-toggle"]').trigger('click')
    expect(result().find('.markdown-body').exists()).toBe(false)

    // 组条本身也可收起：步骤行退场，摘要条回到收起态。
    await wrapper.find('[data-testid="chat-tool-group"]').trigger('click')
    await flush()
    expect(wrapper.findAll('[data-testid="chat-tool-step"]')).toHaveLength(0)
    expect(wrapper.find('[data-testid="chat-tool-group"]').attributes('aria-expanded')).toBe('false')
  })

  it('出错结果行带 ✗ 标记，同样可折叠展开', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([
        messageRow(1, { role: 'assistant', text: '调用工具 Bash：ls' }),
        messageRow(2, { role: 'user', text: '工具出错：command not found' }),
      ]),
    )
    const wrapper = mountPanel()
    await flush()
    await expandGroup(wrapper)

    const errorRow = wrapper.findAll('[data-testid="chat-tool-step"]')[1]!
    expect(errorRow.text()).toContain('✗')
    expect(errorRow.text()).toContain('command not found')
    expect(errorRow.find('.markdown-body').exists()).toBe(false)

    await errorRow.find('[data-testid="chat-tool-result-toggle"]').trigger('click')
    expect(wrapper.findAll('[data-testid="chat-tool-step"]')[1]!.find('.markdown-body').exists()).toBe(true)
  })

  it('展开态不因翻页/增量拉取丢失：重复拉取后保持展开（组与结果行都是）', async () => {
    listSessionMessages.mockResolvedValue(toolTurnPage())
    const wrapper = mountPanel()
    await flush()
    await expandGroup(wrapper)
    await wrapper.findAll('[data-testid="chat-tool-step"]')[1]!.find('[data-testid="chat-tool-result-toggle"]').trigger('click')
    expect(wrapper.findAll('[data-testid="chat-tool-step"]')[1]!.find('.markdown-body').exists()).toBe(true)

    // agent.message 触发增量拉取（无新消息）：展开态保持。
    const ev: StreamEvent = {
      seq: 1,
      type: StreamEventType.AgentMessage,
      ref_id: 'sess-1',
      payload: { claude_session_id: 'sess-1', max_seq: 4 },
      created_at: '2026-01-02T00:10:00Z',
    }
    await wrapper.vm.$nextTick()
    const { dispatchEvent } = await import('@/realtime/wiring')
    dispatchEvent(ev)
    await flush()

    expect(wrapper.findAll('[data-testid="chat-tool-step"]')[1]!.find('.markdown-body').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-tool-group"]').attributes('aria-expanded')).toBe('true')
  })
})
