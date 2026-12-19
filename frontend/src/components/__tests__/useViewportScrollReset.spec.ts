// useViewportScrollReset 单元测试（输入框 blur 触发的文档滚动复位）：
// 组合式只负责对话页输入框这一处——blur 立即复位 + 下一帧 + ~120ms 后各补
// 一次（iOS 延迟还原的兜底）、卸载移除 blur 监听并取消未决补拍。全局的
// visualViewport“键盘收起”监听与应用初始化在 src/viewport 的用例里。
// jsdom 没有真实滚动 API：滚动用可断言 spy，调度用可取消队列（test-utils）。
import { defineComponent, h, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useViewportScrollReset } from '@/components/useViewportScrollReset'
import { installQueuedTimers, type QueuedTimers } from '@/test-utils/queuedTimers'

const scrollToMock = vi.fn()
let timers: QueuedTimers

async function flushWatch(): Promise<void> {
  await nextTick()
  await nextTick()
}

beforeEach(() => {
  scrollToMock.mockReset()
  vi.spyOn(window, 'scrollTo').mockImplementation(scrollToMock)
  Object.defineProperty(window, 'innerHeight', { configurable: true, value: 768 })
  // 预置一个非零滚动偏移：模拟键盘把文档顶上去后残留的状态。
  document.documentElement.scrollTop = 400
  document.body.scrollTop = 400
  timers = installQueuedTimers()
})

afterEach(() => {
  vi.restoreAllMocks()
})

// 挂一个最小壳组件（组合式要求在 setup 里调用）；target 由测试在挂载后
// 填充，模拟“van-field 内部 textarea 挂载后才拿到”的真实接线。
function mountHarness() {
  return mount(
    defineComponent({
      setup(_, { expose }) {
        const target = ref<EventTarget | null>(null)
        expose({ target })
        useViewportScrollReset({ blurTarget: target })
        return () => h('div')
      },
    }),
  )
}

async function attachTextarea(wrapper: { vm: unknown }): Promise<HTMLTextAreaElement> {
  const el = document.createElement('textarea')
  document.body.appendChild(el)
  ;(wrapper.vm as { target: EventTarget | null }).target = el
  await flushWatch()
  return el
}

describe('useViewportScrollReset', () => {
  it('blur 立即复位窗口滚动，下一帧与 ~120ms 后各补一次', async () => {
    const wrapper = mountHarness()
    const el = await attachTextarea(wrapper)

    el.dispatchEvent(new Event('blur'))

    // 立即一次：窗口滚回顶部，两个文档级偏移也归零。
    expect(scrollToMock).toHaveBeenCalledTimes(1)
    expect(scrollToMock).toHaveBeenCalledWith(0, 0)
    expect(document.documentElement.scrollTop).toBe(0)
    expect(document.body.scrollTop).toBe(0)

    // 下一帧一次、~120ms 后一次。
    timers.flushFrames()
    expect(scrollToMock).toHaveBeenCalledTimes(2)
    timers.flushTimeouts()
    expect(scrollToMock).toHaveBeenCalledTimes(3)

    wrapper.unmount()
  })

  it('卸载移除 blur 监听、取消未决补拍', async () => {
    const wrapper = mountHarness()
    const el = await attachTextarea(wrapper)

    el.dispatchEvent(new Event('blur'))
    expect(scrollToMock).toHaveBeenCalledTimes(1)

    wrapper.unmount()

    // 未决的下一帧与 ~120ms 补拍已取消（cancel 被调到、flush 不再放行），
    // 卸载后的 blur 也不再复位。
    expect(timers.cancelRafSpy).toHaveBeenCalled()
    expect(timers.clearTimeoutSpy).toHaveBeenCalled()
    timers.flushFrames()
    timers.flushTimeouts()
    expect(scrollToMock).toHaveBeenCalledTimes(1)

    el.dispatchEvent(new Event('blur'))
    expect(scrollToMock).toHaveBeenCalledTimes(1)
  })

  it('blurTarget 一直为空时不崩、不装监听（jsdom 无 visualViewport 也无碍）', async () => {
    const wrapper = mountHarness()
    await flushWatch()

    expect(() => timers.flushFrames()).not.toThrow()
    expect(scrollToMock).not.toHaveBeenCalled()

    wrapper.unmount()
  })
})
