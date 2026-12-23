// 高危操作邮箱二次验证（票 26）的前端状态：统一验证弹窗、发码冷却、
// 连续失败的锁定倒计时与设置页的解锁状态。请求层经 stepUpGate 调
// begin()，用户完成验证后原请求由 client.ts 自动重试一次。
import { defineStore } from 'pinia'
import { emitStepUpUnlocked } from '@/api/authEvents'
import { ApiError } from '@/api/client'
import {
  getStepUpStatus,
  relockStepUp,
  requestStepUpCode,
  verifyStepUpCode,
} from '@/api/endpoints'
import type { StepUpStatus } from '@/api/schema'
import { setStepUpResolver } from '@/api/stepUpGate'

// 发码冷却（服务端默认 60 秒）：本地也给按钮一个倒计时，避免无谓请求。
const RESEND_COOLDOWN_MS = 60_000

// 模块级 Promise：并发失败共享同一次弹窗与同一个结果。不放进 Pinia state，
// 避免把不可序列化的 Promise 暴露给模板。
let pendingResolve: ((unlocked: boolean) => void) | null = null
let pendingPromise: Promise<boolean> | null = null

interface StepUpState {
  required: boolean
  unlocked: boolean
  expiresAt: string | null
  lockedUntil: string | null
  modalOpen: boolean
  sending: boolean
  verifying: boolean
  // 弹窗内提示：errorKey 优先（i18n），否则显示 errorText（服务端说明）。
  errorKey: string
  errorText: string
  // 倒计时时间点（epoch ms）：发码冷却与账号锁定。
  cooldownUntil: number
  lockUntil: number
}

export const useStepUpStore = defineStore('stepUp', {
  state: (): StepUpState => ({
    required: false,
    unlocked: false,
    expiresAt: null,
    lockedUntil: null,
    modalOpen: false,
    sending: false,
    verifying: false,
    errorKey: '',
    errorText: '',
    cooldownUntil: 0,
    lockUntil: 0,
  }),
  actions: {
    // install 注册请求层拦截器：App 挂载时调用一次。
    install(): void {
      setStepUpResolver((error) => this.begin(error))
    },

    // begin 打开验证弹窗。并发调用返回同一个 Promise，只弹一个弹窗。
    begin(error: ApiError): Promise<boolean> {
      if (pendingPromise !== null) return pendingPromise
      this.modalOpen = true
      this.errorKey = ''
      this.errorText = ''
      this.applyLockFromError(error)
      pendingPromise = new Promise<boolean>((resolve) => {
        pendingResolve = resolve
      })
      return pendingPromise
    },

    // finish 关闭弹窗并把结果交给请求层（true=已验证，false=取消）。
    finish(unlocked: boolean): void {
      this.modalOpen = false
      this.sending = false
      this.verifying = false
      const resolve = pendingResolve
      pendingResolve = null
      pendingPromise = null
      if (resolve !== null) resolve(unlocked)
    },

    cancel(): void {
      this.finish(false)
    },

    // loadStatus 拉服务端状态：登录后与设置页打开时调用。
    async loadStatus(): Promise<void> {
      try {
        const status = await getStepUpStatus()
        this.applyStatus(status)
      } catch {
        // 状态读取失败不阻塞页面：弹窗仍会在真正遇到 403/429 时出现。
      }
    },

    applyStatus(status: StepUpStatus): void {
      this.required = status.required
      this.unlocked = status.unlocked
      this.expiresAt = status.expires_at
      this.lockedUntil = status.locked_until
      if (status.unlocked) {
        this.lockUntil = 0
      } else if (status.retry_after > 0) {
        this.lockUntil = Date.now() + status.retry_after * 1000
      }
    },

    applyLockFromError(error: ApiError): void {
      if (error.retryAfter !== null && error.retryAfter > 0) {
        this.lockUntil = Date.now() + error.retryAfter * 1000
      }
      if (error.code === 'step_up_locked') {
        this.errorKey = 'stepUp.lockedError'
      }
    },

    // sendCode 发送验证码；冷却期内不发，锁定期间由服务端拒绝。
    async sendCode(): Promise<void> {
      if (this.sending || this.isLocked() || this.cooldownUntil > Date.now()) return
      this.sending = true
      this.errorKey = ''
      this.errorText = ''
      try {
        await requestStepUpCode()
        this.cooldownUntil = Date.now() + RESEND_COOLDOWN_MS
      } catch (err) {
        this.captureError(err)
      } finally {
        this.sending = false
      }
    },

    // verify 提交 6 位验证码；成功后关闭弹窗并让原请求重试。rememberDays
    // 是「N 天内不再要求」的勾选档位（票 78：1/3/7，0=不勾，缺省 0）。
    // 「0=不带键」的请求体规则只在 endpoints 一处收敛（审查修复轻5）。
    async verify(code: string, rememberDays = 0): Promise<void> {
      if (this.verifying || this.isLocked()) return
      this.verifying = true
      this.errorKey = ''
      this.errorText = ''
      try {
        const status = await verifyStepUpCode(code, rememberDays)
        this.applyStatus(status)
        this.finish(true)
        // 票 46：默认全拦后 403 会停掉长轮询，验证成功要发信号让
        // realtime/wiring 重新拉起循环（与续期成功的 auth.recovered 同法）。
        emitStepUpUnlocked()
      } catch (err) {
        this.captureError(err)
      } finally {
        this.verifying = false
      }
    },

    // relock 主动立即上锁。
    async relock(): Promise<void> {
      await relockStepUp()
      this.unlocked = false
      this.expiresAt = null
    },

    // captureError 把服务端错误映射成弹窗里的提示；已知错误用 i18n 词条，
    // 其余直接显示服务端说明。
    captureError(err: unknown): void {
      if (err instanceof ApiError) {
        if (err.code === 'step_up_locked') {
          this.applyLockFromError(err)
          this.errorKey = 'stepUp.lockedError'
          return
        }
        if (err.code === 'rate_limited' && err.retryAfter !== null) {
          this.cooldownUntil = Date.now() + err.retryAfter * 1000
          this.errorKey = 'stepUp.rateLimited'
          return
        }
        this.errorText = err.message
        return
      }
      this.errorKey = 'stepUp.networkError'
    },

    isLocked(): boolean {
      return this.lockUntil > Date.now()
    },
  },
})