// 本机窗口徽标的组件级用例（remote-agent 票 33）：origin=local_window 的消
// 消息旁渲染“本机窗口”徽标（user/assistant 都标），普通消息不标；分叉警示
// 由代理另插的 role=system 行承载，沿用既有系统行样式。端点 mock 与挂载方
// 式同 SessionChatPanelToolSteps.spec.ts（拆分文件是不让既有 spec 再膨胀）。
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

describe('本机窗口徽标（票 33）', () => {
  it('origin=local_window 的消息带徽标（user/assistant 都标），普通消息不带', async () => {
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
    // 前两条带徽标，文案走 i18n（中文环境是“本机窗口”）。
    expect(rows[0]!.find('[data-testid="chat-origin-local"]').exists()).toBe(true)
    expect(rows[0]!.find('[data-testid="chat-origin-local"]').text()).toBe('本机窗口')
    expect(rows[1]!.find('[data-testid="chat-origin-local"]').exists()).toBe(true)
    // 普通消息不带徽标。
    expect(rows[2]!.find('[data-testid="chat-origin-local"]').exists()).toBe(false)
  })

  it('分叉警示系统行走既有系统行样式（无徽标）', async () => {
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
    // 系统行：沿用 session-chat__system 样式，不带徽标。
    expect(rows[0]!.find('.session-chat__system').exists()).toBe(true)
    expect(rows[0]!.find('[data-testid="chat-origin-local"]').exists()).toBe(false)
    expect(rows[0]!.text()).toContain('分叉')
    // 后随的旧窗口消息照常带徽标。
    expect(rows[1]!.find('[data-testid="chat-origin-local"]').exists()).toBe(true)
  })
})
