// 图片气泡组件的用例（票 56）：按占位宽高先占位、加载中骨架、各占位状态
// 的文案与重试、滚到可见才发请求（无观察器环境按可见处理）、助手离线时不
// 发请求、恢复在线自动补图、卸载释放 blob。取图在 api/images（这里打桩），
// 可见性判定在 useChatImage（观察器用可控桩钉住）。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ChatImageBubble from '@/components/ChatImageBubble.vue'
import ChatTimelineRow from '@/components/ChatTimelineRow.vue'
import { mountWithApp } from '@/test-utils/mount'
import * as images from '@/api/images'
import { ApiError } from '@/api/client'
import type { AgentMessage } from '@/api/schema'

vi.mock('@/api/images', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  fetchChatImage: vi.fn(),
}))

const fetchChatImage = vi.mocked(images.fetchChatImage)

// 可控的观察器桩：默认不可见，show() 让元素进入视野。观察器由
// useChatImage 在 target 绑定后异步构造，show 前先 flush 一拍等它就位。
let observerCallback: IntersectionObserverCallback | null = null
class FakeIntersectionObserver {
  constructor(cb: IntersectionObserverCallback) {
    observerCallback = cb
  }
  observe(): void {}
  disconnect(): void {}
  unobserve(): void {}
  takeRecords(): IntersectionObserverEntry[] {
    return []
  }
}

async function show(): Promise<void> {
  await flushPromises()
  observerCallback?.([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver)
  await flushPromises()
}

// jsdom 没有 createObjectURL/revokeObjectURL：装上可断言的桩。
let urlSeq = 0
const urlCreate = vi.fn((): string => {
  urlSeq += 1
  return `blob:u${urlSeq}`
})
const urlRevoke = vi.fn()

const PLACEHOLDER_TEXT = JSON.stringify({
  v: 1,
  sid: 'abc',
  line: '01234567-89ab-cdef-0123-456789abcdef',
  n: 0,
  w: 640,
  h: 480,
  bytes: 2048,
  type: 'image/png',
  sha256: 'a'.repeat(64),
})

function imageMessage(overrides: Partial<AgentMessage> = {}): AgentMessage {
  return { seq: 7, role: 'user', content_type: 'image', text: PLACEHOLDER_TEXT, created_at: '2026-01-02T00:00:00Z', ...overrides }
}

function mountBubble(props: Partial<{ agentOnline: boolean; message: AgentMessage }> = {}): VueWrapper {
  return mountWithApp(ChatImageBubble, {
    props: { sessionID: 'sess-1', message: imageMessage(), ...props },
  }) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  observerCallback = null
  urlSeq = 0
  fetchChatImage.mockReset()
  vi.stubGlobal('IntersectionObserver', FakeIntersectionObserver)
  Object.defineProperty(globalThis.URL, 'createObjectURL', { value: urlCreate, configurable: true })
  Object.defineProperty(globalThis.URL, 'revokeObjectURL', { value: urlRevoke, configurable: true })
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('ChatImageBubble（票 56 图片气泡）', () => {
  it('滚到可见才发请求；取到后按占位宽高显示预览图', async () => {
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    const wrapper = mountBubble()
    await flushPromises()
    // 不可见：一个请求都没有。
    expect(fetchChatImage).not.toHaveBeenCalled()
    await show()
    expect(fetchChatImage).toHaveBeenCalledWith('sess-1', imageMessage(), 'preview', expect.anything())
    const img = wrapper.find('[data-testid="chat-image-preview"]')
    expect(img.exists()).toBe(true)
    expect(img.attributes('src')).toBe('blob:u1')
    // 占位宽高进属性：比例正确、加载中不跳动。
    expect(img.attributes('width')).toBe('640')
    expect(img.attributes('height')).toBe('480')
    expect(img.attributes('alt')).toBe('图片')
    expect(wrapper.find('[data-testid="chat-image-bubble"]').attributes('data-state')).toBe('ready')
  })

  it('加载中显示骨架（不跳动），取到后骨架退场', async () => {
    // 用 holder 对象存 resolve：闭包内赋值后主流程仍能调用（TS 窄化不会
    // 穿透回调，直接用 let 变量会被收窄成 never）。
    const deferred: { resolve: ((b: Blob) => void) | null } = { resolve: null }
    fetchChatImage.mockImplementation(
      () =>
        new Promise<Blob>((resolve) => {
          deferred.resolve = resolve
        }),
    )
    const wrapper = mountBubble()
    await show()
    expect(wrapper.find('[data-testid="chat-image-skeleton"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-image-preview"]').exists()).toBe(false)
    deferred.resolve?.(new Blob(['x']))
    await flushPromises()
    expect(wrapper.find('[data-testid="chat-image-skeleton"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-image-preview"]').exists()).toBe(true)
  })

  it('助手离线时不发请求，显示离线文案；恢复在线后屏幕里的占位自动补图', async () => {
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    const wrapper = mountBubble({ agentOnline: false })
    await show()
    expect(fetchChatImage).not.toHaveBeenCalled()
    const note = wrapper.find('[data-testid="chat-image-note"]')
    expect(note.exists()).toBe(true)
    expect(note.text()).toContain('远程助手不在线')
    expect(wrapper.find('[data-testid="chat-image-retry"]').exists()).toBe(true)
    // 恢复在线：自动补图，不用用户动手。
    await wrapper.setProps({ agentOnline: true })
    await flushPromises()
    expect(fetchChatImage).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="chat-image-preview"]').exists()).toBe(true)
  })

  it('图已不在电脑上（404）显示对应文案，可点重试', async () => {
    fetchChatImage.mockRejectedValue(new ApiError(404, 'not_found', '图已不在'))
    const wrapper = mountBubble()
    await show()
    const note = wrapper.find('[data-testid="chat-image-note"]')
    expect(note.text()).toContain('这张图已不在电脑上')
    expect(wrapper.find('[data-testid="chat-image-bubble"]').attributes('data-state')).toBe('gone')
    // 手动重试：再发一次请求。
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    await wrapper.find('[data-testid="chat-image-retry"]').trigger('click')
    await flushPromises()
    expect(fetchChatImage).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="chat-image-preview"]').exists()).toBe(true)
  })

  it('其他失败显示可重试的失败文案', async () => {
    fetchChatImage.mockRejectedValue(new ApiError(500, 'internal', '服务端错误'))
    const wrapper = mountBubble()
    await show()
    expect(wrapper.find('[data-testid="chat-image-note"]').text()).toContain('图片暂时取不过来')
    expect(wrapper.find('[data-testid="chat-image-retry"]').exists()).toBe(true)
  })

  it('预览图可点开全屏（expand 事件）', async () => {
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    const wrapper = mountBubble()
    await show()
    await wrapper.find('[data-testid="chat-image-expand"]').trigger('click')
    expect(wrapper.emitted('expand')).toHaveLength(1)
  })

  it('卸载时释放 blob（revokeObjectURL）', async () => {
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    const wrapper = mountBubble()
    await show()
    expect(urlRevoke).not.toHaveBeenCalled()
    wrapper.unmount()
    expect(urlRevoke).toHaveBeenCalledWith('blob:u1')
  })

  it('没有观察器的环境（jsdom/极老浏览器）按可见处理，挂载即取', async () => {
    vi.stubGlobal('IntersectionObserver', undefined)
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    mountWithApp(ChatImageBubble, { props: { sessionID: 'sess-1', message: imageMessage() } })
    await flushPromises()
    expect(fetchChatImage).toHaveBeenCalledTimes(1)
  })
})

describe('ChatTimelineRow 的图片分支（票 56 审查）', () => {
  it('缺会话 ID 时不渲染图片气泡（避免请求 /sessions//…），走占位卡', () => {
    const wrapper = mountWithApp(ChatTimelineRow, {
      props: {
        item: { kind: 'message', key: 'msg-7', msg: imageMessage() },
        denyOnTimeout: false,
        sessionID: '',
        agentOnline: true,
      },
    })
    expect(wrapper.find('[data-testid="chat-image-bubble"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-unsupported"]').exists()).toBe(true)
  })
})
