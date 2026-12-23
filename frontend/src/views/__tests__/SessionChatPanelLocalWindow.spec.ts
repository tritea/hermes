// 本机窗口补传标注的组件级用例（remote-agent 票 33 建、票 76 改位）：
// origin=local_window 的消息上方一行“本机窗口补传”淡色小字（user/assistant
// 都标，不再占行内一列），普通消息不标；历史回填批次没有 origin，不标但
// CLI 注入标签同样收敛；分叉警示由代理另插的 role=system 行承载，沿用既有
// 系统行样式。端点 mock 与挂载方式同 SessionChatPanelToolSteps.spec.ts
// （拆分文件是不让既有 spec 再膨胀）。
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

function mountPanel(): VueWrapper {
  return mountWithApp(SessionChatPanel, { props: { sessionID: 'sess-1', running: false } }) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  listSessionMessages.mockReset()
  getSettings.mockResolvedValue({ instruction_templates: [], deny_on_timeout: true } as never)
  listRequestsHistory.mockResolvedValue({ items: [], total: 0 })
})

describe('本机窗口补传标注（票 33 建、票 76 改位）', () => {
  it('origin=local_window 的消息标注在正文上方（user/assistant 都标），普通消息不标', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([
        messageRow(1, { role: 'user', text: '旧窗口的提问', origin: 'local_window' }),
        messageRow(2, { role: 'assistant', text: '旧窗口里的回答', origin: 'local_window' }),
        messageRow(3, { role: 'user', text: '网页发出去的消息' }),
      ]),
    )
    const wrapper = mountPanel()
    await flush()

    const rows = wrapper.findAll('[data-testid="chat-message"]')
    expect(rows).toHaveLength(3)
    // 徽标文案走 i18n（中文环境是“本机窗口补传”）。
    const badge = rows[0]!.find('[data-testid="chat-origin-local"]')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toBe('本机窗口补传')
    // 标注在正文上方：行内正文前只有标注这一个元素，正文紧随其后；
    // jsdom 无布局，纵排版式按 --relayed 类名钉住（user 行右对齐）。
    expect(rows[0]!.element.children).toHaveLength(2)
    expect(rows[0]!.element.children[0]).toBe(badge.element)
    expect(rows[0]!.element.children[1]?.classList.contains('markdown-body')).toBe(true)
    expect(rows[0]!.classes()).toContain('session-chat__row--relayed')
    // assistant 行同样标注在上、正文在下（左对齐的纵排）。
    const badgeAssistant = rows[1]!.find('[data-testid="chat-origin-local"]')
    expect(badgeAssistant.exists()).toBe(true)
    expect(rows[1]!.element.children[0]).toBe(badgeAssistant.element)
    expect(rows[1]!.element.children[1]?.classList.contains('markdown-body')).toBe(true)
    expect(rows[1]!.classes()).toContain('session-chat__row--relayed')
    // 普通消息不标，也不挂纵排类。
    expect(rows[2]!.find('[data-testid="chat-origin-local"]').exists()).toBe(false)
    expect(rows[2]!.classes()).not.toContain('session-chat__row--relayed')
  })

  it('分叉警示系统行走既有系统行样式（无标注）', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([
        messageRow(1, {
          role: 'system',
          text: '检测到本机窗口在此对话被接管后仍有写入（已同步到网页）；请勿再用旧窗口继续此对话，以免两边分叉',
        }),
        messageRow(2, { role: 'user', text: '旧窗口的提问', origin: 'local_window' }),
      ]),
    )
    const wrapper = mountPanel()
    await flush()

    const rows = wrapper.findAll('[data-testid="chat-message"]')
    expect(rows).toHaveLength(2)
    // 系统行：沿用 session-chat__system 样式，不带标注。
    expect(rows[0]!.find('.session-chat__system').exists()).toBe(true)
    expect(rows[0]!.find('[data-testid="chat-origin-local"]').exists()).toBe(false)
    expect(rows[0]!.text()).toContain('分叉')
    // 后随的旧窗口消息照常带标注。
    expect(rows[1]!.find('[data-testid="chat-origin-local"]').exists()).toBe(true)
  })

  it('历史回填批次没有 origin：不标，但 CLI 注入标签同样收敛（票 76）', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([messageRow(1, { text: '<system-reminder>保持简短</system-reminder>\n看看测试' })]),
    )
    const wrapper = mountPanel()
    await flush()

    const rows = wrapper.findAll('[data-testid="chat-message"]')
    expect(rows).toHaveLength(1)
    expect(rows[0]!.find('[data-testid="chat-origin-local"]').exists()).toBe(false)
    // 注入标签收敛成小字行（默认收起），正文照常显示。
    expect(rows[0]!.find('[data-testid="chat-harness-toggle"]').text()).toBe('系统提示 1 段')
    expect(rows[0]!.find('[data-testid="chat-harness-body"]').exists()).toBe(false)
    expect(rows[0]!.text()).toContain('看看测试')
  })
})
