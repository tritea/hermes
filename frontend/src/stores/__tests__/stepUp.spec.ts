// 邮箱安全验证 store（票 26）：并发失败只弹一个弹窗、验证成功/取消的
// 结果传给请求层、发码冷却、锁定倒计时与主动上锁。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

vi.mock('@/api/endpoints', () => ({
  getStepUpStatus: vi.fn(),
  requestStepUpCode: vi.fn(),
  verifyStepUpCode: vi.fn(),
  relockStepUp: vi.fn(),
}))

import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { onStepUpUnlocked } from '@/api/authEvents'
import { useStepUpStore } from '@/stores/stepUp'

const unlockedStatus = {
  required: true,
  unlocked: true,
  expires_at: new Date(Date.now() + 30 * 60 * 1000).toISOString(),
  locked_until: null,
  retry_after: 0,
}

describe('stepUp store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  // 无论用例是否中途失败，都把模块级等待中的弹窗收掉，避免状态串场。
  afterEach(() => {
    useStepUpStore().finish(false)
  })

  it('并发 403 只打开一个弹窗，验证成功后所有等待者都放行', async () => {
    const store = useStepUpStore()
    store.install()
    vi.mocked(endpoints.verifyStepUpCode).mockResolvedValue(unlockedStatus)

    const error = new ApiError(403, 'step_up_required', '请先完成邮箱安全验证')
    const first = store.begin(error)
    const second = store.begin(error)

    expect(store.modalOpen).toBe(true)

    await store.verify('123456')

    // 两个等待者都收到同一个结果，且只调用了一次验证接口。
    await expect(first).resolves.toBe(true)
    await expect(second).resolves.toBe(true)
    expect(endpoints.verifyStepUpCode).toHaveBeenCalledTimes(1)
    expect(store.modalOpen).toBe(false)
    expect(store.unlocked).toBe(true)
    expect(store.expiresAt).toBe(unlockedStatus.expires_at)
    // 票 78：rememberDays 缺省 0，端点层据此不带 remember_days 键。
    expect(endpoints.verifyStepUpCode).toHaveBeenCalledWith('123456', 0)
  })

  // 票 78：档位原样传给接口（0=不勾，端点层据此不带 remember_days 键）。
  it('verify 把记住档位原样传给接口（0=不勾）', async () => {
    const store = useStepUpStore()
    vi.mocked(endpoints.verifyStepUpCode).mockResolvedValue(unlockedStatus)
    store.begin(new ApiError(403, 'step_up_required', '请先完成邮箱安全验证'))

    await store.verify('123456')
    expect(endpoints.verifyStepUpCode).toHaveBeenCalledWith('123456', 0)

    vi.mocked(endpoints.verifyStepUpCode).mockClear()
    await store.verify('123456', 7)
    expect(endpoints.verifyStepUpCode).toHaveBeenCalledWith('123456', 7)
  })

  // 票 46：默认全拦后长轮询也会因 403 停下，验证成功要发出接线信号让
  // realtime/wiring 重新拉起循环。
  it('验证成功发出 step_up.unlocked 信号', async () => {
    const store = useStepUpStore()
    vi.mocked(endpoints.verifyStepUpCode).mockResolvedValue(unlockedStatus)
    const signal = vi.fn()
    const off = onStepUpUnlocked(signal)
    try {
      store.begin(new ApiError(403, 'step_up_required', '请先完成邮箱安全验证'))
      await store.verify('123456')
      expect(signal).toHaveBeenCalledTimes(1)
    } finally {
      off()
    }
  })

  it('验证失败不发信号（循环不该在没解锁时被拉起）', async () => {
    const store = useStepUpStore()
    vi.mocked(endpoints.verifyStepUpCode).mockRejectedValue(
      new ApiError(400, 'validation_failed', '验证码不正确'),
    )
    const signal = vi.fn()
    const off = onStepUpUnlocked(signal)
    try {
      store.begin(new ApiError(403, 'step_up_required', '请先完成邮箱安全验证'))
      await store.verify('000000')
      expect(signal).not.toHaveBeenCalled()
    } finally {
      off()
    }
  })

  it('取消验证：等待者收到 false，弹窗关闭', async () => {
    const store = useStepUpStore()
    const pending = store.begin(new ApiError(403, 'step_up_required', '请先完成邮箱安全验证'))
    expect(store.modalOpen).toBe(true)

    store.cancel()

    await expect(pending).resolves.toBe(false)
    expect(store.modalOpen).toBe(false)
  })

  it('锁定状态：倒计时期间不发码、不验证', async () => {
    const store = useStepUpStore()
    const pending = store.begin(new ApiError(429, 'step_up_locked', '已锁定', 120))
    expect(store.isLocked()).toBe(true)
    expect(store.errorKey).toBe('stepUp.lockedError')

    await store.sendCode()
    await store.verify('123456')
    expect(endpoints.requestStepUpCode).not.toHaveBeenCalled()
    expect(endpoints.verifyStepUpCode).not.toHaveBeenCalled()

    vi.useFakeTimers()
    vi.setSystemTime(Date.now() + 121_000)
    expect(store.isLocked()).toBe(false)
    vi.useRealTimers()
    store.cancel()
    await expect(pending).resolves.toBe(false)
  })

  it('发码成功后进入 60 秒冷却，冷却期内不重复请求', async () => {
    const store = useStepUpStore()
    vi.mocked(endpoints.requestStepUpCode).mockResolvedValue(undefined)

    await store.sendCode()
    expect(endpoints.requestStepUpCode).toHaveBeenCalledTimes(1)
    const cooldown = store.cooldownUntil
    expect(cooldown).toBeGreaterThan(Date.now())

    await store.sendCode()
    // 冷却期内不重复发码。
    expect(endpoints.requestStepUpCode).toHaveBeenCalledTimes(1)
  })

  it('发码被限流时用 retry_after 更新冷却', async () => {
    const store = useStepUpStore()
    vi.mocked(endpoints.requestStepUpCode).mockRejectedValue(
      new ApiError(429, 'rate_limited', '操作过于频繁', 42),
    )

    await store.sendCode()

    expect(store.errorKey).toBe('stepUp.rateLimited')
    expect(store.cooldownUntil).toBeGreaterThan(Date.now() + 40_000)
  })

  it('立即锁定清掉解锁态', async () => {
    const store = useStepUpStore()
    vi.mocked(endpoints.relockStepUp).mockResolvedValue(undefined)
    store.unlocked = true
    store.expiresAt = unlockedStatus.expires_at

    await store.relock()

    expect(store.unlocked).toBe(false)
    expect(store.expiresAt).toBeNull()
    expect(endpoints.relockStepUp).toHaveBeenCalledTimes(1)
  })
})