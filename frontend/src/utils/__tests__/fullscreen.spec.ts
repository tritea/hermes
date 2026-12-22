// 全屏切换用例（remote-agent 票 45 的能力判定；本票加竖屏锁定）：支持
// Fullscreen API 的环境切换并顺带锁竖屏（进全屏锁 portrait、退出解锁）。
// 锁定是增强动作——引擎没有 screen.orientation、lock 不是函数、Promise
// 拒绝或同步抛错都静默跳过，全屏本身不受影响；不支持的环境（iOS Safari）
// 判定为假，切换不产生任何调用。
import { afterEach, describe, expect, it, vi } from 'vitest'
import { isFullscreenSupported, toggleFullscreen, useFullscreenActive } from '@/utils/fullscreen'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

type Fn = ReturnType<typeof vi.fn>

// stubFullscreen 装一套全屏 API 替身；supported=false 时把 document 的
// fullscreenEnabled 置假、requestFullscreen 摘掉（真实的不支持环境两个
// 都缺）。screen.orientation 缺省不装，需要观察锁定时用 stubOrientation。
function stubFullscreen(supported: boolean): { request: Fn; exit: Fn } {
  const request = vi.fn().mockResolvedValue(undefined)
  const exit = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(document.documentElement, 'requestFullscreen', { value: supported ? request : undefined, configurable: true })
  Object.defineProperty(document, 'exitFullscreen', { value: exit, configurable: true })
  Object.defineProperty(document, 'fullscreenEnabled', { value: supported, configurable: true })
  Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
  return { request, exit }
}

// stubOrientation 装一个 screen.orientation 替身；用例可用 overrides 换成
// 会拒绝/抛错的 lock 或无声的 unlock。
function stubOrientation(overrides: Partial<{ lock: Fn; unlock: Fn }> = {}): { lock: Fn; unlock: Fn } {
  const lock = overrides.lock ?? vi.fn().mockResolvedValue(undefined)
  const unlock = overrides.unlock ?? vi.fn()
  vi.stubGlobal('screen', { orientation: { lock, unlock } })
  return { lock, unlock }
}

describe('fullscreen（票 45；本票加竖屏锁定）', () => {
  it('支持环境：判定为真，切换时先请求整页全屏再锁竖屏', async () => {
    const { request } = stubFullscreen(true)
    const order: string[] = []
    request.mockImplementation(async () => {
      order.push('request')
    })
    const { lock, unlock } = stubOrientation({
      lock: vi.fn(async () => {
        order.push('lock')
      }),
    })
    expect(isFullscreenSupported()).toBe(true)
    await toggleFullscreen()
    expect(request).toHaveBeenCalledTimes(1)
    expect(lock).toHaveBeenCalledTimes(1)
    expect(lock).toHaveBeenCalledWith('portrait')
    expect(order, '先全屏后锁竖屏').toEqual(['request', 'lock'])
    expect(unlock, '进入全屏不解锁').not.toHaveBeenCalled()
  })

  it('锁定被拒（Promise 拒绝）：全屏切换照常完成，不抛错', async () => {
    stubFullscreen(true)
    const { lock } = stubOrientation({ lock: vi.fn().mockRejectedValue(new Error('refused')) })
    await expect(toggleFullscreen()).resolves.toBeUndefined()
    expect(lock).toHaveBeenCalledTimes(1)
  })

  it('锁定同步抛错（个别引擎）：同样静默', async () => {
    stubFullscreen(true)
    const { lock } = stubOrientation({
      lock: vi.fn(() => {
        throw new Error('sync throw')
      }),
    })
    await expect(toggleFullscreen()).resolves.toBeUndefined()
    expect(lock).toHaveBeenCalledTimes(1)
  })

  it('screen.orientation 缺席（jsdom/老引擎）：跳过锁定，全屏照常', async () => {
    const { request } = stubFullscreen(true)
    vi.stubGlobal('screen', {})
    await toggleFullscreen()
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('orientation.lock 不是函数：跳过锁定，不报错', async () => {
    const { request } = stubFullscreen(true)
    vi.stubGlobal('screen', { orientation: { unlock: vi.fn() } })
    await toggleFullscreen()
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('不支持环境（iOS Safari 无 document.fullscreenEnabled）：判定为假，切换不产生任何调用', async () => {
    const { request, exit } = stubFullscreen(false)
    const { lock, unlock } = stubOrientation()
    expect(isFullscreenSupported()).toBe(false)
    await toggleFullscreen()
    expect(request).not.toHaveBeenCalled()
    expect(exit).not.toHaveBeenCalled()
    expect(lock).not.toHaveBeenCalled()
    expect(unlock).not.toHaveBeenCalled()
  })

  it('全屏中再切换：退出全屏并解除竖屏锁定，不重复请求', async () => {
    const { request, exit } = stubFullscreen(true)
    const { lock, unlock } = stubOrientation()
    Object.defineProperty(document, 'fullscreenElement', { value: document.body, configurable: true })
    await toggleFullscreen()
    expect(exit).toHaveBeenCalledTimes(1)
    expect(request, '全屏中切换走退出').not.toHaveBeenCalled()
    expect(lock, '退出不锁竖屏').not.toHaveBeenCalled()
    expect(unlock).toHaveBeenCalledTimes(1)
  })
})

// 票 71 A：全屏状态的响应式判定（模块级单例）。与既有函数同一口径——
// 判定在订阅时现读 document，不在模块加载期缓存，测试替换能力后立即生效。
describe('useFullscreenActive（票 71 A：模块级单例）', () => {
  it('判定随 fullscreenchange 翻转，返回只读状态', () => {
    stubFullscreen(true)
    const active = useFullscreenActive()
    expect(active.value).toBe(false)

    Object.defineProperty(document, 'fullscreenElement', { value: document.body, configurable: true })
    document.dispatchEvent(new Event('fullscreenchange'))
    expect(active.value).toBe(true)

    Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
    document.dispatchEvent(new Event('fullscreenchange'))
    expect(active.value).toBe(false)
  })

  it('多处订阅共享同一份状态，第二次订阅不再重复挂监听', () => {
    stubFullscreen(true)
    const addSpy = vi.spyOn(document, 'addEventListener')
    const fullscreenAdds = (): number => addSpy.mock.calls.filter(([type]) => type === 'fullscreenchange').length

    const first = useFullscreenActive()
    const afterFirst = fullscreenAdds()
    const second = useFullscreenActive()
    expect(fullscreenAdds(), '多处订阅不重复挂 fullscreenchange').toBe(afterFirst)
    expect(second).toBe(first)

    Object.defineProperty(document, 'fullscreenElement', { value: document.body, configurable: true })
    document.dispatchEvent(new Event('fullscreenchange'))
    expect(first.value).toBe(true)
    expect(second.value, '两个订阅者看到同一份状态').toBe(true)
  })

  it('订阅时现读 document：替换能力后立即生效（不在模块加载期缓存）', () => {
    Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
    document.dispatchEvent(new Event('fullscreenchange'))
    stubFullscreen(true)
    const active = useFullscreenActive()
    expect(active.value).toBe(false)

    // 模拟“进入全屏”后不再发事件：新订阅者也立即读到当前状态。
    Object.defineProperty(document, 'fullscreenElement', { value: document.body, configurable: true })
    expect(useFullscreenActive().value).toBe(true)
  })

  it('document 没有事件能力（SSR/极老环境）：不抛错，状态退化常假', () => {
    Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
    Object.defineProperty(document, 'addEventListener', { value: undefined, configurable: true })
    try {
      const active = useFullscreenActive()
      expect(active.value).toBe(false)
    } finally {
      // 摘掉自有属性，恢复原型上的 addEventListener。
      delete (document as unknown as Record<string, unknown>).addEventListener
    }
  })
})
