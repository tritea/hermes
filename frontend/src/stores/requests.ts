// 收件箱 store：pending 请求列表（api.md 第 7 节 GET /requests?status=pending）
// 加实时事件的增量维护。挂载时全量拉一次；request.created/updated 事件
// 到达时按摘要视图更新。TODO(后端)：票 07 目前只往进程内总线发布
// request.created/updated，还没写入用户事件流，长轮询暂时收不到这两类
// 事件——前端先行按契约实现，事件开始发布后无需改动。
import { defineStore } from 'pinia'
import { ApiError } from '@/api/client'
import { listRequests, submitDecision } from '@/api/endpoints'
import type { DecisionBody } from '@/api/endpoints'
import { requestSummarySchema } from '@/api/schema'
import type { RequestSummary } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'

// inboxPageLimit 是收件箱一次拉取的条数上限（接口上限 100）。
const inboxPageLimit = 50

// DecideOutcome 描述一次决策提交的结果：ok 提交成功；conflict 是
// 409 request_not_pending（请求已经结束，卡片按已处理收走）。
export type DecideOutcome = 'ok' | 'conflict'

interface RequestsState {
  items: RequestSummary[]
  loading: boolean
  loadedOnce: boolean
}

export const useRequestsStore = defineStore('requests', {
  state: (): RequestsState => ({ items: [], loading: false, loadedOnce: false }),
  getters: {
    pendingCount: (state): number => state.items.length,
  },
  actions: {
    // refreshPending 全量拉一次 pending 列表（挂载时、决策后）。
    async refreshPending(): Promise<void> {
      this.loading = true
      try {
        this.items = await listRequests('pending', 1, inboxPageLimit)
        this.loadedOnce = true
      } finally {
        this.loading = false
      }
    },
    // applyEvent 处理一条实时事件：request.created 前插新卡片，
    // request.updated 状态离开 pending 就收走卡片，还在 pending 就更新。
    // 载荷不合摘要 schema 的按事件忽略（向前兼容，不打断循环）。
    applyEvent(ev: StreamEvent): void {
      if (ev.type === StreamEventType.RequestCreated) {
        this.upsertParsed(ev.payload, true)
        return
      }
      if (ev.type === StreamEventType.RequestUpdated) {
        this.upsertParsed(ev.payload, false)
      }
    },
    upsertParsed(payload: unknown, created: boolean): void {
      const parsed = requestSummarySchema.safeParse(payload)
      if (!parsed.success) return
      const item = parsed.data
      const existing = this.items.findIndex((it) => it.id === item.id)
      if (item.status !== 'pending') {
        if (existing >= 0) this.items = this.items.filter((it) => it.id !== item.id)
        return
      }
      if (existing >= 0) {
        const next = [...this.items]
        next[existing] = item
        this.items = next
        return
      }
      if (created) this.items = [item, ...this.items]
    },
    // removeRequest 把一张卡片按已处理收走（决策提交成功或冲突后调用）。
    removeRequest(id: string): void {
      this.items = this.items.filter((it) => it.id !== id)
    },
    // decide 提交决策：成功与 409 都把卡片收走；409 由调用方提示
    // “请求已经结束”。
    async decide(id: string, body: DecisionBody): Promise<DecideOutcome> {
      try {
        await submitDecision(id, body)
        this.removeRequest(id)
        return 'ok'
      } catch (err) {
        if (err instanceof ApiError && err.code === 'request_not_pending') {
          this.removeRequest(id)
          return 'conflict'
        }
        throw err
      }
    },
  },
})
