// 对话面板的模型取值（票 58）：发送把会话行上的 model/effort 一并交给
// 端点（服务器据此下发并参与签名）；没有取值时保持旧调用形态；模型切换
// 在途禁用输入与发送。从 SessionChatPanel.spec 拆出（该文件已到 800 行）。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { MessagesPage } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

vi.mock('@/api/endpoints', () => ({
  listSessionMessages: vi.fn(),
  sendSessionMessage: vi.fn(),
  interruptSession: vi.fn(),
  getSettings: vi.fn(),
  listRequestsHistory: vi.fn(),
  getRequestDetail: vi.fn(),
  submitDecision: vi.fn(),
}))

const listSessionMessages = vi.mocked(endpoints.listSessionMessages)
const sendSessionMessage = vi.mocked(endpoints.sendSessionMessage)
const getSettings = vi.mocked(endpoints.getSettings)
const listRequestsHistory = vi.mocked(endpoints.listRequestsHistory)
const getRequestDetail = vi.mocked(endpoints.getRequestDetail)
const submitDecision = vi.mocked(endpoints.submitDecision)

async function flush(times = 5): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function emptyPage(): MessagesPage {
  return { messages: [], has_more: false }
}

beforeEach(() => {
  setActivePinia(createPinia())
  listSessionMessages.mockReset()
  sendSessionMessage.mockReset()
  getSettings.mockReset()
  listRequestsHistory.mockReset()
  getRequestDetail.mockReset()
  submitDecision.mockReset()
  listSessionMessages.mockResolvedValue(emptyPage())
  getSettings.mockResolvedValue({ instruction_templates: [], deny_on_timeout: true } as never)
  listRequestsHistory.mockResolvedValue({ items: [], total: 0 })
  getRequestDetail.mockRejectedValue(new Error('no detail in this test'))
  submitDecision.mockResolvedValue({ status: 'approved', response_status: 'sent' })
})

describe('SessionChatPanel 模型取值（票 58）', () => {
  it('发送把 model/effort 一并交给端点（服务端据此下发并签名）', async () => {
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: false, model: 'sonnet', effort: 'high' },
    }) as VueWrapper
    await flush()

    await wrapper.find('[data-testid="chat-input"] textarea').setValue('带模型发送')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    expect(sendSessionMessage).toHaveBeenCalledWith('sess-1', '带模型发送', undefined, 'sonnet', 'high')
  })

  it('没有取值（旧会话/默认）：仍按旧形态调用（不附加空字段）', async () => {
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: false },
    }) as VueWrapper
    await flush()

    await wrapper.find('[data-testid="chat-input"] textarea').setValue('旧形态')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    expect(sendSessionMessage).toHaveBeenCalledWith('sess-1', '旧形态')
  })

  it('switching：输入与发送禁用（避免用旧取值签名的消息与已更新的行对不上）', async () => {
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: false, switching: true },
    }) as VueWrapper
    await flush()

    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="chat-send"]').attributes('disabled')).toBeDefined()
  })
})