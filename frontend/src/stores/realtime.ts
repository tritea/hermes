// 实时事件 store（system-design 第 7 节）：长轮询拿到事件后按 type
// 分发到这里。本票先保存事件流本身（有界、不可变更新）；收件箱与会话
// 状态的精化随票 08、票 14 的 store 接入——它们可以在 apply 的分支里
// 调各自 store 的 action。
import { defineStore } from 'pinia'
import type { StreamEvent } from '@/api/schema'

// realtimeEventCap 是保存在 store 里的事件条数上限：事件流 7 天保留期
// 内可能有大量条目，网页只关心最近的一段（够用即止）。
const realtimeEventCap = 200

interface RealtimeState {
  events: StreamEvent[]
  lastSeq: number
}

export const useRealtimeStore = defineStore('realtime', {
  state: (): RealtimeState => ({ events: [], lastSeq: 0 }),
  actions: {
    // apply 分发一条事件：未知类型忽略（向前兼容），其余按序号保序追加。
    apply(ev: StreamEvent): void {
      if (ev.seq <= this.lastSeq) return
      this.events = [...this.events, ev].slice(-realtimeEventCap)
      this.lastSeq = ev.seq
    },
    // applyMany 按返回顺序分发一批事件（GET /events 的一页）。
    applyMany(evs: StreamEvent[]): void {
      for (const ev of evs) this.apply(ev)
    },
    // reset 清空事件流：登出时调用，避免下一个登录看到上一个用户的事件。
    reset(): void {
      this.events = []
      this.lastSeq = 0
    },
  },
})
