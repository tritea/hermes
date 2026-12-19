// useFullscreen 组合式用例：supported 是环境能力的读法；active 跟随
// document 的 fullscreenchange（fullscreenElement 非空即真，jsdom 常缺
// 该属性——缺了按不在全屏收）；监听每个调用方一份，卸载即摘；document
// 没有事件能力（SSR/极老环境）时不挂监听也不出错。
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import { useFullscreen } from '@/composables/useFullscreen'

type FullscreenState = ReturnType<typeof useFullscreen>

// mountHarness 挂一个最小宿主组件（composable 的卸载清理只能在 setup 里
// 注册）：状态收进 bag 供断言，渲染 active 便于看响应式。
function mountHarness(): { wrapper: VueWrapper; state: FullscreenState } {
  const bag: Partial<FullscreenState> = {}
  const Host = defineComponent({
    setup() {
      Object.assign(bag, useFullscreen())
      return () => h('span', String(bag.active?.value === true))
    },
  })
  return { wrapper: mount(Host) as VueWrapper, state: bag as FullscreenState }
}

// stubDocument 摆 document 的全屏能力与当前状态（jsdom 原生都缺；
// requestFullscreen 也得给——isFullscreenSupported 两个条件都要看）。
function stubDocument(options: { supported?: boolean; element?: unknown } = {}): void {
  Object.defineProperty(document.documentElement, 'requestFullscreen', { value: vi.fn().mockResolvedValue(undefined), configurable: true })
  Object.defineProperty(document, 'fullscreenEnabled', { value: options.supported === true, configurable: true })
  Object.defineProperty(document, 'fullscreenElement', { value: options.element ?? null, configurable: true })
}

afterEach(() => {
  vi.restoreAllMocks()
  delete (document as unknown as Record<string, unknown>).fullscreenEnabled
  delete (document as unknown as Record<string, unknown>).fullscreenElement
})

describe('useFullscreen', () => {
  it('supported 反映环境能力：不支持为假，支持为真', () => {
    stubDocument({ supported: false })
    const first = mountHarness()
    expect(first.state.supported.value).toBe(false)
    first.wrapper.unmount()

    stubDocument({ supported: true })
    const second = mountHarness()
    expect(second.state.supported.value).toBe(true)
    second.wrapper.unmount()
  })

  it('active 初始为当前状态（不在全屏为假），随 fullscreenchange 翻转', async () => {
    stubDocument()
    const { wrapper, state } = mountHarness()
    expect(state.active.value).toBe(false)
    expect(wrapper.text()).toBe('false')

    Object.defineProperty(document, 'fullscreenElement', { value: document.body, configurable: true })
    document.dispatchEvent(new Event('fullscreenchange'))
    await wrapper.vm.$nextTick()
    expect(state.active.value).toBe(true)
    expect(wrapper.text()).toBe('true')

    Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
    document.dispatchEvent(new Event('fullscreenchange'))
    await wrapper.vm.$nextTick()
    expect(state.active.value).toBe(false)
    wrapper.unmount()
  })

  it('卸载摘掉 fullscreenchange 监听（每个调用方一份）', () => {
    stubDocument()
    const addSpy = vi.spyOn(document, 'addEventListener')
    const removeSpy = vi.spyOn(document, 'removeEventListener')
    const { wrapper } = mountHarness()

    const registered = addSpy.mock.calls.filter(([type]) => type === 'fullscreenchange')
    expect(registered, '挂载时恰好挂一份监听').toHaveLength(1)
    const handler = registered[0]![1]

    wrapper.unmount()
    expect(removeSpy).toHaveBeenCalledWith('fullscreenchange', handler)
  })

  it('document 没有事件能力（SSR/极老环境）：不挂监听，能力照常返回', () => {
    stubDocument({ supported: true })
    Object.defineProperty(document, 'addEventListener', { value: undefined, configurable: true })
    try {
      const { wrapper, state } = mountHarness()
      expect(state.supported.value).toBe(true)
      expect(state.active.value).toBe(false)
      expect(state.toggle, 'toggle 仍可用').toBeTypeOf('function')
      wrapper.unmount()
    } finally {
      // 摘掉自有属性，恢复原型上的 addEventListener。
      delete (document as unknown as Record<string, unknown>).addEventListener
    }
  })

  it('toggle 走 utils 的 toggleFullscreen（支持时点击路径请求全屏）', async () => {
    stubDocument({ supported: true })
    const request = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(document.documentElement, 'requestFullscreen', { value: request, configurable: true })
    const { state } = mountHarness()
    await state.toggle()
    expect(request).toHaveBeenCalledTimes(1)
  })
})
