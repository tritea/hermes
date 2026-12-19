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
// 端读 clientX/clientY 与 pointerId 兜底）。pointerId 缺省 0（单指场景）。
function pointerEvent(type: string, x: number, y: number, pointerId = 0): MouseEvent {
  const ev = new MouseEvent(type, { clientX: x, clientY: y, bubbles: true })
  Object.defineProperty(ev, 'pointerId', { value: pointerId })
  return ev
}

function mountLightbox(props: Partial<{ agentOnline: boolean; previewUrl: string }> = {}): VueWrapper {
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

  it('原图取不到时停在预览图上并提示（气泡已取到的预览垫底）', async () => {
    fetchChatImage.mockRejectedValue(new ApiError(504, 'agent_offline', '远程助手未响应'))
    const wrapper = mountLightbox({ previewUrl: 'blob:preview-9' })
    await flushPromises()
    const base = document.body.querySelector('[data-testid="chat-image-preview-base"]')
    expect(base).not.toBeNull()
    expect(base?.getAttribute('src')).toBe('blob:preview-9')
    expect(document.body.querySelector('[data-testid="chat-image-note"]')).not.toBeNull()
    wrapper.unmount()
  })

  it('捏合放大后抬一指继续拖动，缩放不塌（余一指切成拖动）', async () => {
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    const wrapper = mountLightbox()
    await flushPromises()
    const stage = document.body.querySelector('[data-testid="chat-image-stage"]') as HTMLElement
    // 双指从 100px 捏到 200px：缩放 2 倍。
    stage.dispatchEvent(pointerEvent('pointerdown', 300, 400, 1))
    stage.dispatchEvent(pointerEvent('pointerdown', 400, 400, 2))
    window.dispatchEvent(pointerEvent('pointermove', 500, 400, 2))
    await flushPromises()
    let img = document.body.querySelector('[data-testid="chat-image-original"]') as HTMLElement
    expect(img.style.transform).toContain('scale(2)')
    // 抬起第二根手指后，第一根继续拖：缩放保持，位移跟手。
    window.dispatchEvent(pointerEvent('pointerup', 500, 400, 2))
    window.dispatchEvent(pointerEvent('pointermove', 310, 410, 1))
    await flushPromises()
    img = document.body.querySelector('[data-testid="chat-image-original"]') as HTMLElement
    expect(img.style.transform).toContain('scale(2)')
    expect(img.style.transform).not.toContain('scale(1)')
    wrapper.unmount()
  })

  it('双击按元素中心换算平移：正中双击不位移，靠边双击偏移量有限', async () => {
    fetchChatImage.mockResolvedValue(new Blob(['x']))
    const wrapper = mountLightbox()
    await flushPromises()
    const stage = document.body.querySelector('[data-testid="chat-image-stage"]') as HTMLElement
    // 舞台中心 (200,200)：element 从 (100,100) 到 (300,300)。
    stage.getBoundingClientRect = () =>
      ({ left: 100, top: 100, width: 200, height: 200, right: 300, bottom: 300, x: 100, y: 100, toJSON: () => ({}) }) as DOMRect
    stage.dispatchEvent(new MouseEvent('dblclick', { clientX: 200, clientY: 200, bubbles: true }))
    await flushPromises()
    let img = document.body.querySelector('[data-testid="chat-image-original"]') as HTMLElement
    // 浏览器会把两个 0 归一成 translate(0px)，两种写法都算“不位移”。
    expect(img.style.transform).toMatch(/translate\(0px(?:, 0px)?\)/)
    expect(img.style.transform).toContain('scale(2.5)')
    // 还原后再在左上方向双击：平移按 (点-中心)*(1-2.5) = (75,75)，而不是
    // 按 0,0 原点算出的 -225。
    stage.dispatchEvent(new MouseEvent('dblclick', { clientX: 200, clientY: 200, bubbles: true }))
    await flushPromises()
    stage.dispatchEvent(new MouseEvent('dblclick', { clientX: 150, clientY: 150, bubbles: true }))
    await flushPromises()
    img = document.body.querySelector('[data-testid="chat-image-original"]') as HTMLElement
    expect(img.style.transform).toContain('translate(75px, 75px)')
    wrapper.unmount()
  })
})
