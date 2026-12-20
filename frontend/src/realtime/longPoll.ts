// 全局长轮询循环（tech-doc 第 5 节长轮询）：首次游标从 0 开始，先以
// wait=0 追平历史存量（dispatch 标 replay，调用方只补数据），再进入
// GET /events?cursor=&wait=25 的正常长轮询，拿到事件按返回顺序 dispatch
// 给调用方（store 分发），并用回应里的 cursor 继续下一轮。页面不可见或
// 离线时暂停（打断在途请求），恢复时立即唤醒；出错按 1s 起步指数退避、
// 上限 30s；401/403 直接停止，交给认证层先续期；返回的 stop() 供登出时
// 停掉循环。
import { envelopeSchema, eventsPageSchema } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'

// pollWaitSeconds 与退避边界（api.md 第 9 节、工单 12）。
const pollWaitSeconds = 25
const backoffStartMs = 1000
const backoffMaxMs = 30000

// LongPollDeps 是循环的依赖：getToken 与 dispatch 必给；fetchImpl、
// documentRef 仅供测试注入，缺省用全局 fetch 与 document。
export interface LongPollDeps {
  // getToken 取 Access Token；返回 null 视为已登出，循环立即停止。
  getToken(): string | null
  // dispatch 收到一条事件（顺序与服务端一致）。replay=true 表示这是页面
  // 加载时的历史补数据（游标从 0 追平存量），不是本次加载后新到的事件。
  dispatch(ev: StreamEvent, replay?: boolean): void
  fetchImpl?: typeof fetch
  documentRef?: Document
  baseUrl?: string
}

// LongPollHandle 是启动循环得到的句柄：stop 供登出停循环，done 在循环
// 完全退出后 settle（测试与登出流程可以等它）。
export interface LongPollHandle {
  stop(): void
  done: Promise<void>
}

// startLongPoll 启动全局循环。同一时刻只应有一个循环（登录后启动、
// 登出停止）。
export function startLongPoll(deps: LongPollDeps): LongPollHandle {
  const fetchImpl = deps.fetchImpl ?? fetch
  const doc: Document | undefined = deps.documentRef ?? globalThis.document
  const base = deps.baseUrl ?? '/api/v1'
  let cursor = 0
  let stopped = false
  let inFlight: AbortController | null = null
  let wakeSleep: (() => void) | null = null
  let wakeResume: (() => void) | null = null

  const paused = (): boolean =>
    (doc?.hidden ?? false) || !navigator.onLine

  const sleep = (ms: number): Promise<void> =>
    new Promise((resolve) => {
      const id = setTimeout(resolve, ms)
      wakeSleep = () => {
        wakeSleep = null
        clearTimeout(id)
        resolve()
      }
    })

  // waitForResume 挂起循环直到页面恢复可见、网络恢复或循环被停止。
  const waitForResume = (): Promise<void> =>
    new Promise((resolve) => {
      wakeResume = () => {
        wakeResume = null
        resolve()
      }
    })

  // pauseNow 打断在途请求：循环在 catch 里发现暂停，转去等恢复。
  const pauseNow = (): void => {
    inFlight?.abort()
  }

  // resumeNow 唤醒挂起中的循环；没有在等待就什么都不做（下一轮自会检查）。
  const resumeNow = (): void => {
    wakeResume?.()
    wakeSleep?.()
  }

  const onVisibilityChange = (): void => {
    if (doc?.hidden) pauseNow()
    else resumeNow()
  }
  const onOnline = (): void => {
    resumeNow()
  }
  const onOffline = (): void => {
    pauseNow()
  }
  doc?.addEventListener('visibilitychange', onVisibilityChange)
  window.addEventListener('online', onOnline)
  window.addEventListener('offline', onOffline)

  async function run(): Promise<void> {
    let failures = 0
    // 首次游标从 0 开始：先以 wait=0 追平历史存量（这些是页面加载前的
    // 旧事件，dispatch 标 replay，调用方只补数据、不做“新到提示”），
    // 追到空页后再进入正常长轮询。
    let catchingUp = true
    try {
      while (!stopped) {
        if (paused()) {
          await waitForResume()
          continue
        }
        const token = deps.getToken()
        if (token === null) return // 已登出：循环停止
        const controller = new AbortController()
        inFlight = controller
        const wait = catchingUp ? 0 : pollWaitSeconds
        try {
          const res = await fetchImpl(`${base}/events?cursor=${cursor}&wait=${wait}`, {
            headers: { Authorization: `Bearer ${token}` },
            signal: controller.signal,
          })
          // 401/403 停止：认证层对普通请求先续期，循环由登录流程重启。
          if (res.status === 401 || res.status === 403) return
          if (!res.ok) throw new PollError(`events request failed with status ${res.status}`)
          const env = envelopeSchema.parse(await res.json())
          if (!env.success) {
            throw new PollError(`events envelope error: ${env.error?.code ?? 'unknown'}`)
          }
          const page = eventsPageSchema.parse(env.data)
          for (const ev of page.events) deps.dispatch(ev, catchingUp)
          cursor = page.cursor
          if (catchingUp && page.events.length === 0) catchingUp = false
          failures = 0
        } catch {
          if (stopped) return
          if (paused()) continue // 暂停打断不算错误：等恢复后立即重试
          const delay = Math.min(backoffMaxMs, backoffStartMs * 2 ** failures)
          failures += 1
          await sleep(delay)
        } finally {
          inFlight = null
        }
      }
    } finally {
      doc?.removeEventListener('visibilitychange', onVisibilityChange)
      window.removeEventListener('online', onOnline)
      window.removeEventListener('offline', onOffline)
    }
  }

  const done = run()
  return {
    stop(): void {
      stopped = true
      inFlight?.abort()
      wakeResume?.()
      wakeSleep?.()
    },
    done,
  }
}

// PollError 标记一轮请求失败（网络、HTTP 状态或回应不合包络）。
class PollError extends Error {}
