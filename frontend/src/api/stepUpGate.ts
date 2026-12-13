// 高危操作邮箱二次验证（票 26）的请求层拦截点。
//
// client.ts 不能直接 import Pinia store（会形成 client → store → endpoints →
// client 的循环），这里放一个可注入的解析器：StepUpModal 挂载时由
// stores/stepUp 注册；请求层遇到 403 step_up_required / 429 step_up_locked
// 时调用它，等用户完成验证后再重试原请求一次。
import type { ApiError } from '@/api/client'

export type StepUpResolver = (error: ApiError) => Promise<boolean>

let resolver: StepUpResolver | null = null
// 并发失败共享同一次验证：只弹一个弹窗、只等一个结果。
let inFlight: Promise<boolean> | null = null

// setStepUpResolver 注册验证弹窗解析器；传 null 取消注册。
export function setStepUpResolver(fn: StepUpResolver | null): void {
  resolver = fn
}

// isStepUpError 报告这个业务错误是否需要邮箱安全验证。
export function isStepUpError(error: ApiError): boolean {
  return error.code === 'step_up_required' || error.code === 'step_up_locked'
}

// shouldInterceptStepUp 报告某次请求失败是否应交给验证弹窗：
// 验证接口自身、退出登录与实时长轮询永远不拦截。
export function shouldInterceptStepUp(path: string, anonymous: boolean | undefined): boolean {
  if (anonymous) return false
  if (path.startsWith('/auth/step-up')) return false
  if (path === '/auth/logout') return false
  if (path.startsWith('/events')) return false
  return true
}

// resolveStepUp 打开验证弹窗并等它结束；没有注册解析器时直接返回 false。
// 并发调用共享同一个 Promise，保证只弹一个弹窗。
export function resolveStepUp(error: ApiError): Promise<boolean> {
  if (resolver === null) return Promise.resolve(false)
  if (inFlight !== null) return inFlight
  inFlight = resolver(error).finally(() => {
    inFlight = null
  })
  return inFlight
}