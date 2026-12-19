// 会话面板的图片气泡与全屏看图集成用例（票 56，ADR-0015）：content_type=
// image 的占位消息渲染成图片气泡（不再走“暂不支持”卡），滚到可见后取到
// 预览；点开进全屏看图，关闭即收起；坏占位与其他未知类型照旧走占位卡。
// 端点 mock 与挂载方式同 SessionChatPanelToolSteps.spec.ts；取图在
// api/images 打桩（面板其余用例没有图片消息，不经过这条路径）。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { AgentMessage, MessagesPage } from '@/api/schema'
import * as images from '@/api/images'

vi.mock('@/api/endpoints', () => ({
  listSessionMessages: vi.fn(),
  sendSessionMessage: vi.fn(),
  getSettings: vi.fn(),
  listRequestsHistory: vi.fn(),
  getRequestDetail: vi.fn(),
  submitDecision: vi.fn(),
}))

// 面板经由 ChatTimelineRow → ChatImageBubble → useChatImage 调取图：打桩
// 到模块边界（预览图与原图都从这里出）。
vi.mock('@/api/images', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  fetchChatImage: vi.fn(),
}))

const listSessionMessages = vi.mocked(await import('@/api/endpoints').then((m) => m.listSessionMessages))
const fetchChatImage = vi.mocked(images.fetchChatImage)

let urlSeq = 0
const urlCreate = vi.fn((): string => {
  urlSeq += 1
  return `blob:u${urlSeq}`
})
const urlRevoke = vi.fn()

// jsdom 没有观察器：useChatImage 按可见处理，挂载即取（真实浏览器里走
// IntersectionObserver，行为由 ChatImageBubble.spec.ts 钉住）。

function placeholderText(): string {
  return JSON.stringify({
    v: 1,
    sid: 'abc',
    line: '01234567-89ab-cdef-0123-456789abcdef',
    n: 0,
    w: 800,
    h: 600,
    bytes: 4096,
    type: 'image/png',
    sha256: 'a'.repeat(64),
  })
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

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

beforeEach(() => {
  setActivePinia(createPinia())
  urlSeq = 0
  listSessionMessages.mockReset()
  fetchChatImage.mockReset()
  Object.defineProperty(globalThis.URL, 'createObjectURL', { value: urlCreate, configurable: true })
  Object.defineProperty(globalThis.URL, 'revokeObjectURL', { value: urlRevoke, configurable: true })
})

afterEach(() => {
  document.body.innerHTML = ''
})

describe('图片气泡与全屏看图（票 56 面板集成）', () => {
  it('图片消息渲染成图片气泡并取到预览图，不再走“暂不支持”卡', async () => {
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    listSessionMessages.mockResolvedValue(
      pageOf([
        messageRow(1, { text: '帮我看看这张图', role: 'user', content_type: 'text' }),
        messageRow(2, { content_type: 'image', text: placeholderText() }),
      ]),
    )
    const wrapper = mountPanel()
    await flush()

    const bubble = wrapper.find('[data-testid="chat-image-bubble"]')
    expect(bubble.exists()).toBe(true)
    expect(bubble.attributes('data-state')).toBe('ready')
    expect(wrapper.findAll('[data-testid="chat-unsupported"]')).toHaveLength(0)
    const img = wrapper.find('[data-testid="chat-image-preview"]')
    expect(img.exists()).toBe(true)
    expect(img.attributes('src')).toBe('blob:u1')
    // 取图按面板的会话 ID 与预览变体走。
    expect(fetchChatImage).toHaveBeenCalledWith('sess-1', expect.anything(), 'preview', expect.anything())
  })

  it('点开预览图进入全屏看图，关闭后收起', async () => {
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    listSessionMessages.mockResolvedValue(pageOf([messageRow(2, { content_type: 'image', text: placeholderText() })]))
    const wrapper = mountPanel()
    await flush()

    expect(document.body.querySelector('[data-testid="chat-image-lightbox"]')).toBeNull()
    await wrapper.find('[data-testid="chat-image-expand"]').trigger('click')
    await flush()
    // 全屏层 Teleport 到 body；原图取到后渲染。
    expect(document.body.querySelector('[data-testid="chat-image-lightbox"]')).not.toBeNull()
    const close = document.body.querySelector('[data-testid="chat-image-close"]') as HTMLButtonElement
    close.click()
    await flush()
    expect(document.body.querySelector('[data-testid="chat-image-lightbox"]')).toBeNull()
  })

  it('占位解析不出的坏占位与其他未知类型照旧走“暂不支持”卡', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([
        messageRow(1, { content_type: 'image', text: '不是占位 JSON' }),
        messageRow(2, { content_type: 'sticker', text: '未知类型' }),
      ]),
    )
    const wrapper = mountPanel()
    await flush()

    expect(wrapper.find('[data-testid="chat-image-bubble"]').exists()).toBe(false)
    const unsupported = wrapper.findAll('[data-testid="chat-unsupported"]')
    expect(unsupported).toHaveLength(2)
    expect(fetchChatImage).not.toHaveBeenCalled()
  })

  it('远程助手离线（agentOffline）时占位显示离线文案，不发取图请求', async () => {
    listSessionMessages.mockResolvedValue(pageOf([messageRow(2, { content_type: 'image', text: placeholderText() })]))
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: false, agentOffline: true },
    }) as VueWrapper
    await flush()

    const bubble = wrapper.find('[data-testid="chat-image-bubble"]')
    expect(bubble.exists()).toBe(true)
    expect(bubble.attributes('data-state')).toBe('offline')
    expect(bubble.text()).toContain('远程助手不在线')
    expect(fetchChatImage).not.toHaveBeenCalled()
  })
})
