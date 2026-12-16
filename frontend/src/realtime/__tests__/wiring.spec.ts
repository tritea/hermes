// 实时装配的循环生命周期用例：幂等启动、循环自行退出（401/403）后的
// 句柄清理与 auth.recovered 重启。回归背景：循环因 401 停止时 handle
// 残留非空，recovered 的重启被幂等守卫挡住——访问令牌过期一次，realtime
// 直到重新登录前永久静默（长轮询拿不到 delta，收件箱也不再刷新）。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

// fakeHandle 是 done 可控的假循环：exit() 手动 settle done，模拟循环
// 自行退出（401/403 路径，见 longPoll.run 的停止分支）。
function fakeHandle() {
  let resolveDone!: () => void
  const done = new Promise<void>((resolve) => {
    resolveDone = resolve
  })
  return { stop: vi.fn(), done, exit: () => resolveDone() }
}

vi.mock('@/realtime/longPoll', () => ({ startLongPoll: vi.fn() }))
vi.mock('@/api/storage', () => ({ getAccessToken: vi.fn() }))

import { startLongPoll } from '@/realtime/longPoll'
import { getAccessToken } from '@/api/storage'
import { emitAuthRecovered, emitStepUpUnlocked } from '@/api/authEvents'
import { isRealtimeRunning, startRealtime, stopRealtime } from '@/realtime/wiring'

const startLongPollMock = vi.mocked(startLongPoll)
const getTokenMock = vi.mocked(getAccessToken)

// flushMicrotasks 跑几轮微任务：done 的 finally 回调要等决议后的微任务。
async function flushMicrotasks(): Promise<void> {
  for (let i = 0; i < 5; i += 1) {
    await Promise.resolve()
  }
}

beforeEach(() => {
  vi.clearAllMocks()
  stopRealtime()
  getTokenMock.mockReturnValue('tok')
  // 缺省给每个新循环一个独立假句柄；需要拿句柄的用例再用 Once 覆盖。
  startLongPollMock.mockImplementation(() => fakeHandle())
})

afterEach(() => {
  stopRealtime()
})

describe('realtime wiring 循环生命周期', () => {
  it('startRealtime 幂等：重复调用只启动一个循环', () => {
    startRealtime()
    startRealtime()
    expect(startLongPollMock).toHaveBeenCalledTimes(1)
    expect(isRealtimeRunning()).toBe(true)
  })

  it('循环因 401 自行退出后句柄清理，auth.recovered 重启新循环（回归）', async () => {
    const first = fakeHandle()
    startLongPollMock.mockReturnValueOnce(first)
    startRealtime()
    expect(isRealtimeRunning()).toBe(true)

    // 循环自行退出（401/403）：done 决议，句柄必须被清掉。
    first.exit()
    await flushMicrotasks()
    expect(isRealtimeRunning()).toBe(false)

    // 认证层续期成功发出 recovered：新循环被拉起。
    emitAuthRecovered()
    expect(isRealtimeRunning()).toBe(true)
    expect(startLongPollMock).toHaveBeenCalledTimes(2)
  })

  it('循环健在时 auth.recovered 不重启：下一轮自会取新 token', () => {
    startRealtime()
    emitAuthRecovered()
    expect(startLongPollMock).toHaveBeenCalledTimes(1)
    expect(isRealtimeRunning()).toBe(true)
  })

  it('stopRealtime 后 auth.recovered 不重启：订阅已随登出撤销', () => {
    const handle = fakeHandle()
    startLongPollMock.mockReturnValueOnce(handle)
    startRealtime()
    stopRealtime()
    expect(handle.stop).toHaveBeenCalledTimes(1)
    expect(isRealtimeRunning()).toBe(false)

    emitAuthRecovered()
    expect(startLongPollMock).toHaveBeenCalledTimes(1)
    expect(isRealtimeRunning()).toBe(false)
  })

  // 票 46：邮箱验证改成默认全拦后，长轮询也会因 403 step_up_required 停
  // 止；验证通过必须把循环拉起来，否则 realtime 直到刷新前一直静默。
  it('循环因 403 停止后，验证通过（step_up.unlocked）重启新循环', async () => {
    const first = fakeHandle()
    startLongPollMock.mockReturnValueOnce(first)
    startRealtime()

    first.exit()
    await flushMicrotasks()
    expect(isRealtimeRunning()).toBe(false)

    emitStepUpUnlocked()
    expect(isRealtimeRunning()).toBe(true)
    expect(startLongPollMock).toHaveBeenCalledTimes(2)
  })

  it('循环健在时 step_up.unlocked 不重复启动', () => {
    startRealtime()
    emitStepUpUnlocked()
    expect(startLongPollMock).toHaveBeenCalledTimes(1)
    expect(isRealtimeRunning()).toBe(true)
  })

  it('stopRealtime（登出）后 step_up.unlocked 不重启', () => {
    const handle = fakeHandle()
    startLongPollMock.mockReturnValueOnce(handle)
    startRealtime()
    stopRealtime()
    expect(isRealtimeRunning()).toBe(false)

    emitStepUpUnlocked()
    expect(startLongPollMock).toHaveBeenCalledTimes(1)
    expect(isRealtimeRunning()).toBe(false)
  })

  it('旧循环迟到的退出不会清掉新循环的句柄', async () => {
    const first = fakeHandle()
    const second = fakeHandle()
    startLongPollMock.mockReturnValueOnce(first)
    startRealtime()

    // 旧循环还在退出途中时登出又登录：stopRealtime 清句柄，startRealtime
    // 起了第二个循环。
    stopRealtime()
    startLongPollMock.mockReturnValueOnce(second)
    startRealtime()
    expect(isRealtimeRunning()).toBe(true)

    // 旧循环此刻才退出：不得把新循环的句柄误清。
    first.exit()
    await flushMicrotasks()
    expect(isRealtimeRunning()).toBe(true)
    expect(startLongPollMock).toHaveBeenCalledTimes(2)
  })
})
