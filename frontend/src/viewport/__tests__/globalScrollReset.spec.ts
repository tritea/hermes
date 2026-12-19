// 全局滚动复位（移动端软键盘收起后文档残留滚动偏移——列表页/底栏上方多出
// 一段空隙，且路由切换后仍保留）：visualViewport“键盘已收起”的监听在应用
// 级只注册一次、对所有页面生效；键盘未收起不复位；卸载移除监听并取消未决
// 补拍；没有 visualViewport 时安全空转。jsdom 没有 visualViewport：替身 +
// 可断言 spy，时序完全确定。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  installGlobalViewportScrollReset,
  resetWindowScroll,
  uninstallGlobalViewportScrollReset,
} from '@/viewport/scrollReset'
import { installQueuedTimers, type QueuedTimers } from '@/test-utils/queuedTimers'

function createFakeViewport(initialHeight: number) {
  const listeners = new Map<string, Set<() => void>>()
  return {
    height: initialHeight,
    added: [] as Array<[string, () => void]>,
    removed: [] as Array<[string, () => void]>,
    addEventListener(type: string, cb: () => void) {
      this.added.push([type, cb])
      const set = listeners.get(type) ?? new Set()
      set.add(cb)
      listeners.set(type, set)
    },
    removeEventListener(type: string, cb: () => void) {
      this.removed.push([type, cb])
      listeners.get(type)?.delete(cb)
    },
    emit(type: 'resize' | 'scroll') {
      for (const cb of listeners.get(type) ?? []) cb()
    },
  }
}
type FakeViewport = ReturnType<typeof createFakeViewport>

const scrollToMock = vi.fn()
let timers: QueuedTimers

beforeEach(() => {
  scrollToMock.mockReset()
  vi.spyOn(window, 'scrollTo').mockImplementation(scrollToMock)
  Object.defineProperty(window, 'innerHeight', { configurable: true, value: 768 })
  document.documentElement.scrollTop = 400
  document.body.scrollTop = 400
  timers = installQueuedTimers()
})

afterEach(() => {
  uninstallGlobalViewportScrollReset()
  vi.restoreAllMocks()
})

describe('globalScrollReset', () => {
  it('键盘未收起（visualViewport.height 明显矮于 innerHeight）时不复位', () => {
    const viewport = createFakeViewport(400)
    installGlobalViewportScrollReset({ viewport: viewport as never })

    viewport.emit('resize')
    viewport.emit('scroll')
    timers.flushFrames()
    timers.flushTimeouts()

    expect(scrollToMock).not.toHaveBeenCalled()
  })

  it('键盘收起后（高度回到 ≈innerHeight）resize 与 scroll 都复位，补拍三次节奏', () => {
    const viewport = createFakeViewport(400)
    installGlobalViewportScrollReset({ viewport: viewport as never })

    viewport.height = 768
    viewport.emit('resize')
    expect(scrollToMock).toHaveBeenCalledTimes(1)
    expect(scrollToMock).toHaveBeenLastCalledWith(0, 0)
    expect(document.documentElement.scrollTop).toBe(0)
    expect(document.body.scrollTop).toBe(0)

    timers.flushFrames()
    expect(scrollToMock).toHaveBeenCalledTimes(2)
    timers.flushTimeouts()
    expect(scrollToMock).toHaveBeenCalledTimes(3)

    // 之后的 scroll 事件（捏合/平移视口）在键盘收起态同样复位。
    viewport.emit('scroll')
    timers.flushFrames()
    timers.flushTimeouts()
    expect(scrollToMock).toHaveBeenCalledTimes(6)
  })

  it('全局监听只注册一次：重复 install 不叠加监听、复位也不翻倍', () => {
    const viewport = createFakeViewport(768)
    installGlobalViewportScrollReset({ viewport: viewport as never })
    installGlobalViewportScrollReset({ viewport: viewport as never })

    expect(viewport.added.map(([type]) => type)).toEqual(['resize', 'scroll'])

    viewport.emit('resize')
    expect(scrollToMock).toHaveBeenCalledTimes(1)
    timers.flushFrames()
    timers.flushTimeouts()
    expect(scrollToMock).toHaveBeenCalledTimes(3)
  })

  it('卸载移除全部监听、取消未决补拍', () => {
    const viewport = createFakeViewport(768)
    installGlobalViewportScrollReset({ viewport: viewport as never })

    viewport.emit('resize')
    expect(scrollToMock).toHaveBeenCalledTimes(1)

    uninstallGlobalViewportScrollReset()

    expect(viewport.removed).toEqual([['resize', expect.any(Function)], ['scroll', expect.any(Function)]])

    viewport.emit('resize')
    viewport.emit('scroll')
    timers.flushFrames()
    timers.flushTimeouts()
    expect(scrollToMock).toHaveBeenCalledTimes(1)
  })

  it('没有 visualViewport 时安装/卸载都安全空转（jsdom 与老引擎）', () => {
    expect(() => installGlobalViewportScrollReset()).not.toThrow()
    expect(() => installGlobalViewportScrollReset({ viewport: null })).not.toThrow()
    expect(() => uninstallGlobalViewportScrollReset()).not.toThrow()
    expect(scrollToMock).not.toHaveBeenCalled()
  })

  it('resetWindowScroll 直接复位：scrollTo(0,0) + 两个文档级偏移归零', () => {
    resetWindowScroll()
    expect(scrollToMock).toHaveBeenCalledWith(0, 0)
    expect(document.documentElement.scrollTop).toBe(0)
    expect(document.body.scrollTop).toBe(0)
  })
})
