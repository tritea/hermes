// 实时事件 store（system-design 第 7 节）：长轮询拿到事件后按 type
// 分发到这里。事件流本身有界、不可变更新；收件箱与会话状态的精化由各
// store 在 wiring 里调各自的 action。
//
// agent.delta（票 07/08）走专列：流式增量是 bus-only 的易失信号，服务端
// 透传条目不带 seq、游标不推进——它不能进按 seq 去重的 events 主道（否则
// 要么被过滤、要么把 lastSeq 打成 undefined 破坏后续去重），单独一条
// delta 通道 + 单调 deltaCount 做“有新增量”的唤醒信号。
import { defineStore } from 'pinia'
import type { StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'

// realtimeEventCap 是保存在 store 里的事件条数上限：事件流 7 天保留期
// 内可能有大量条目，网页只关心最近的一段（够用即止）。
const realtimeEventCap = 200

// realtimeDeltaCap 是 delta 专列的上限：流式片段高频到达，面板挂载期即
// 时消费（watch deltaCount），这里只兜“面板来不及”的缓冲；被挤掉的片段
// 由终稿补全，无损正确性。
const realtimeDeltaCap = 500

interface RealtimeState {
  events: StreamEvent[]
  lastSeq: number
  // lastReplaySeq 是页面首次加载补数据（历史事件）已追到的 seq：调用方
  // 用它区分“加载前的旧事件”与“本次加载后新到的事件”——旧事件只补
  // 数据，不再弹“新到结果”的提示。
  lastReplaySeq: number
  // deltas 是 agent.delta 专列（与 events 互不污染）；deltaCount 是已收
  // 到的 delta 总数（单调递增，跨 cap 裁剪稳定），面板以它为“有新片段”
  // 的信号并按计数差取尾部新条目。
  deltas: StreamEvent[]
  deltaCount: number
}

export const useRealtimeStore = defineStore('realtime', {
  state: (): RealtimeState => ({ events: [], lastSeq: 0, lastReplaySeq: 0, deltas: [], deltaCount: 0 }),
  actions: {
    // apply 分发一条事件：agent.delta 进专列；其余带 seq 的按序号保序追加
    // 到主道（重复/乱序忽略）。没有 seq 的未知类型忽略（向前兼容）。
    // replay=true 表示页面加载时的历史补数据。
    apply(ev: StreamEvent, replay = false): void {
      if (typeof ev.seq === 'number' && replay && ev.seq > this.lastReplaySeq) {
        this.lastReplaySeq = ev.seq
      }
      if (ev.type === StreamEventType.AgentDelta) {
        this.deltas = [...this.deltas, ev].slice(-realtimeDeltaCap)
        this.deltaCount++
        return
      }
      if (typeof ev.seq !== 'number' || ev.seq <= this.lastSeq) return
      this.events = [...this.events, ev].slice(-realtimeEventCap)
      this.lastSeq = ev.seq
    },
    // isReplay 报告一条事件是不是页面加载时的历史补数据。
    isReplay(ev: StreamEvent): boolean {
      return typeof ev.seq === 'number' && ev.seq <= this.lastReplaySeq
    },
    // applyMany 按返回顺序分发一批事件（GET /events 的一页）。
    applyMany(evs: StreamEvent[], replay = false): void {
      for (const ev of evs) this.apply(ev, replay)
    },
    // reset 清空事件流：登出时调用，避免下一个登录看到上一个用户的事件。
    reset(): void {
      this.events = []
      this.lastSeq = 0
      this.lastReplaySeq = 0
      this.deltas = []
      this.deltaCount = 0
    },
  },
})
