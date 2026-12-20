// 实时装配（system-design 第 7 节“实时”）：一个全局长轮询循环，登录后
// 启动、登出停止；拿到事件先记入 realtime store，再分发给收件箱与提醒
// store。401 时循环自己停止，续期成功（auth.recovered）后在这里重启；
// 票 46 起邮箱验证也是同一回事——默认全拦时 403 step_up_required 同样会
// 停掉循环，验证通过（step_up.unlocked）后在这里重启。
import { startLongPoll } from '@/realtime/longPoll'
import type { LongPollHandle } from '@/realtime/longPoll'
import { onAuthRecovered, onStepUpUnlocked } from '@/api/authEvents'
import { getAccessToken } from '@/api/storage'
import type { StreamEvent } from '@/api/schema'
import { useRealtimeStore } from '@/stores/realtime'
import { useRequestsStore } from '@/stores/requests'
import { useNoticesStore } from '@/stores/notices'

let handle: LongPollHandle | null = null
let offRecovered: (() => void) | null = null
let offStepUpUnlocked: (() => void) | null = null

// dispatchEvent 把一条事件分发给各 store：realtime 记流（保序、未知类型
// 忽略），已知类型再各自精化。replay=true 是页面首次加载的历史补数据。
export function dispatchEvent(ev: StreamEvent, replay = false): void {
  const realtime = useRealtimeStore()
  realtime.apply(ev, replay)
  useRequestsStore().applyEvent(ev)
  useNoticesStore().applyEvent(ev)
}

// startRealtime 启动全局循环：已有循环时是幂等空操作。订阅 auth.recovered，
// 掉线后完成续期时自动重启循环。
export function startRealtime(): void {
  if (handle !== null) return
  const loop = startLongPoll({ getToken: getAccessToken, dispatch: dispatchEvent })
  handle = loop
  // 循环自行退出（longPoll 对 401/403 直接停止，交给认证层续期后经
  // auth.recovered 走这里的重启路径）时清掉句柄。不清的话 handle 恒非
  // 空：recovered 回调与后续 startRealtime 都被幂等守卫挡住，循环直到
  // 重新登录前再也不会被拉起（realtime 永久静默）。等值检查保证旧循环
  // 迟到的退出不会动 stopRealtime 之后新起的循环；stop() 主动停止的路
  // 径由 stopRealtime 自己置 null。
  void loop.done
    .finally(() => {
      if (handle === loop) handle = null
    })
    .catch(() => {
      // 循环异常退出同样清理句柄；退出原因不影响重启路径。
    })
  if (offRecovered === null) {
    offRecovered = onAuthRecovered(() => {
      if (handle !== null) return // 循环还在跑，无需重启
      if (getAccessToken() !== null) startRealtime()
    })
  }
  // 票 46：邮箱验证通过的重启与续期成功同一守卫——循环已在跑就不重复
  // 启动，没有访问令牌（登出 / 验证弹窗取消后又被登出）就不启动。
  if (offStepUpUnlocked === null) {
    offStepUpUnlocked = onStepUpUnlocked(() => {
      if (handle !== null) return
      if (getAccessToken() !== null) startRealtime()
    })
  }
}

// stopRealtime 停止循环并撤销 recovered / step-up 订阅：登出时调用。
export function stopRealtime(): void {
  handle?.stop()
  handle = null
  offRecovered?.()
  offRecovered = null
  offStepUpUnlocked?.()
  offStepUpUnlocked = null
}

// isRealtimeRunning 供测试与诊断使用。
export function isRealtimeRunning(): boolean {
  return handle !== null
}
