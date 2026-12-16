// 全屏按钮的环境判定（remote-agent 票 45）：支持 Fullscreen API 的环境
// 显示按钮并可切换；不支持的环境（iOS Safari）隐藏按钮。判定只读能力，
// 不在模块加载期碰 DOM API 的副作用。
import { afterEach, describe, expect, it, vi } from 'vitest'
import { isFullscreenSupported, toggleFullscreen } from '@/utils/fullscreen'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

// stubFullscreen 装一套全屏 API 替身；supported=false 时把 document 的
// fullscreenEnabled 置假（其余导出保留）。
function stubFullscreen(supported: boolean): { request: ReturnType<typeof vi.fn>; exit: ReturnType<typeof vi.fn> } {
  const request = vi.fn().mockResolvedValue(undefined)
  const exit = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(document.documentElement, 'requestFullscreen', { value: request, configurable: true })
  Object.defineProperty(document, 'exitFullscreen', { value: exit, configurable: true })
  Object.defineProperty(document, 'fullscreenEnabled', { value: supported, configurable: true })
  Object.defineProperty(document, 'fullscreenElement', { value: null, configurable: true })
  return { request, exit }
}

describe('fullscreen（票 45）', () => {
  it('支持环境：判定为真，切换时请求整页全屏', async () => {
    const { request } = stubFullscreen(true)
    expect(isFullscreenSupported()).toBe(true)
    await toggleFullscreen()
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('不支持环境（iOS Safari 无 document.fullscreenEnabled）：判定为假', () => {
    stubFullscreen(false)
    expect(isFullscreenSupported()).toBe(false)
  })

  it('全屏中再切换：退出全屏而不是重复请求', async () => {
    const { request, exit } = stubFullscreen(true)
    Object.defineProperty(document, 'fullscreenElement', { value: document.body, configurable: true })
    await toggleFullscreen()
    expect(exit).toHaveBeenCalledTimes(1)
    expect(request).not.toHaveBeenCalled()
  })
})