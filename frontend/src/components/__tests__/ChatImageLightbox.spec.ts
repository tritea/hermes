// 全屏看图的组件用例（票 56）：进入时才取原图并显示进度（Content-Length
// 缺失走不定长形态）、取不到停在提示上可重试、关闭按钮与 Esc 与下滑关闭、
// 双击放大再双击还原。手势用指针事件实现（不加依赖），用例以 MouseEvent
// 派发同名事件驱动（指针位置照样可传）。
import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ChatImageLightbox from '@/components/ChatImageLightbox.vue'
import { mountWithApp } from '@/test-utils/mount'
import * as images from '@/api/images'
import { ApiError } from '@/api/client'
import type { AgentMessage } from '@/api/schema'

vi.mock('@/api/images', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  fetchChatImage: vi.fn(),
}))

const fetchChatImage = vi.mocked(images.fetchChatImage)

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

function imageMessage(): AgentMessage {
  return { seq: 3, role: 'user', content_type: 'image', text: PLACEHOLDER_TEXT, created_at: '2026-01-02T00:00:00Z' }
}

// pointerEvent 派发一个带坐标的指针事件（jsdom 用 MouseEvent 兜底，监听
// 端读 clientX/clientY 与 pointerId 兜底）。
function pointerEvent(type: string, x: number, y: number): MouseEvent {
  return new MouseEvent(type, { clientX: x, clientY: y, bubbles: true })
}

function mountLightbox(props: Partial<{ agentOnline: boolean }> = {}): VueWrapper {
  return mountWithApp(ChatImageLightbox, {
    props: { sessionID: 'sess-1', message: imageMessage(), ...props },
    attachTo: document.body,
  }) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  urlSeq = 0
  fetchChatImage.mockReset()
  Object.defineProperty(globalThis.URL, 'createObjectURL', { value: urlCreate, configurable: true })
  Object.defineProperty(globalThis.URL, 'revokeObjectURL', { value: urlRevoke, configurable: true })
})

afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

describe('ChatImageLightbox（票 56 全屏看图）', () => {
  it('进入时取原图：加载中显示进度条，取到后显示原图', async () => {
    // holder 对象存 resolve：闭包内赋值后主流程仍能调用（TS 窄化不会穿透
    // 回调，直接用 let 变量会被收窄成 never）。
    const deferred: { resolve: ((b: Blob) => void) | null } = { resolve: null }
    fetchChatImage.mockImplementation(
      (_sid, _msg, variant, onProgress) =>
        new Promise<Blob>((resolve) => {
          // 取图开始即有一段进度（模拟下载中），原图停在 pending。
          onProgress?.({ received: 5, total: 10 })
          deferred.resolve = (b) => {
            onProgress?.({ received: 10, total: 10 })
            resolve(b)
          }
        }),
    )
    const wrapper = mountLightbox()
    await flushPromises()
    // 原图请求带 original 变体。
    expect(fetchChatImage).toHaveBeenCalledWith('sess-1', imageMessage(), 'original', expect.anything())
    const progress = document.body.querySelector('[data-testid="chat-image-progress"]')
    expect(progress).not.toBeNull()
    expect(progress?.getAttribute('data-indeterminate')).toBe('false')
    deferred.resolve?.(new Blob(['xy']))
    await flushPromises()
    const img = document.body.querySelector('[data-testid="chat-image-original"]')
    expect(img).not.toBeNull()
    expect(img?.getAttribute('src')).toBe('blob:u1')
    expect(document.body.querySelector('[data-testid="chat-image-progress"]')).toBeNull()
    wrapper.unmount()
  })

  it('进度缺 Content-Length 时按不定长显示', async () => {
    const deferred: { resolve: ((b: Blob) => void) | null } = { resolve: null }
    fetchChatImage.mockImplementation(
      (_sid, _msg, _variant, onProgress) =>
        new Promise<Blob>((resolve) => {
          deferred.resolve = (b) => {
            onProgress?.({ received: 4, total: null })
            resolve(b)
          }
        }),
    )
    const wrapper = mountLightbox()
    await flushPromises()
    expect(document.body.querySelector('[data-testid="chat-image-progress"]')?.getAttribute('data-indeterminate')).toBe('true')
    deferred.resolve?.(new Blob(['x']))
    await flushPromises()
    wrapper.unmount()
  })

  it('原图取不到：停在提示上，可重试，不自己关掉', async () => {
    fetchChatImage.mockRejectedValue(new ApiError(504, 'agent_offline', '远程助手未响应'))
    const wrapper = mountLightbox()
    await flushPromises()
    const note = document.body.querySelector('[data-testid="chat-image-note"]')
    expect(note?.textContent).toContain('原图暂时取不过来')
    expect(wrapper.emitted('close')).toBeUndefined()
    // 重试再战。
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    ;(document.body.querySelector('[data-testid="chat-image-retry"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(fetchChatImage).toHaveBeenCalledTimes(2)
    expect(document.body.querySelector('[data-testid="chat-image-original"]')).not.toBeNull()
    wrapper.unmount()
  })

  it('关闭按钮与 Esc 都能关闭；卸载释放 blob', async () => {
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    const wrapper = mountLightbox()
    await flushPromises()
    const close = document.body.querySelector('[data-testid="chat-image-close"]') as HTMLButtonElement
    close.click()
    await flushPromises()
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()

    const second = mountLightbox()
    await flushPromises()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(second.emitted('close')).toHaveLength(1)
    second.unmount()
    expect(urlRevoke).toHaveBeenCalled()
  })

  it('双击放大、再双击还原', async () => {
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    const wrapper = mountLightbox()
    await flushPromises()
    const stage = document.body.querySelector('[data-testid="chat-image-stage"]') as HTMLElement
    stage.dispatchEvent(new MouseEvent('dblclick', { clientX: 200, clientY: 200, bubbles: true }))
    await flushPromises()
    const img = document.body.querySelector('[data-testid="chat-image-original"]') as HTMLElement
    expect(img.style.transform).toContain('scale(2.5')
    stage.dispatchEvent(new MouseEvent('dblclick', { clientX: 0, clientY: 0, bubbles: true }))
    await flushPromises()
    expect(img.style.transform).toContain('scale(1)')
    wrapper.unmount()
  })

  it('下滑超过阈值关闭，小幅拖动不关闭', async () => {
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    const wrapper = mountLightbox()
    await flushPromises()
    const stage = document.body.querySelector('[data-testid="chat-image-stage"]') as HTMLElement
    // 小幅拖动：不关闭，松手回弹。
    stage.dispatchEvent(pointerEvent('pointerdown', 100, 200))
    window.dispatchEvent(pointerEvent('pointermove', 100, 220))
    window.dispatchEvent(pointerEvent('pointerup', 100, 220))
    await flushPromises()
    expect(wrapper.emitted('close')).toBeUndefined()
    // 下滑 180px：关闭。
    stage.dispatchEvent(pointerEvent('pointerdown', 100, 200))
    window.dispatchEvent(pointerEvent('pointermove', 100, 300))
    window.dispatchEvent(pointerEvent('pointermove', 100, 380))
    window.dispatchEvent(pointerEvent('pointerup', 100, 380))
    await flushPromises()
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })
})
