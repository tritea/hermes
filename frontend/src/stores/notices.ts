// 提醒 store（收件箱“最近的提醒”）：挂载时全量拉取（GET /notices，
// 票 13 落地）+ 长轮询 notice.created 事件增量，标记已读走 POST
// /notices/{id}/read。事件只做增量与保序，列表的权威状态在服务端。
import { defineStore } from 'pinia'
import { noticePayloadSchema } from '@/api/schema'
import type { NoticeItem, NoticePayload, NoticeSession } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'
import { listNotices, markNoticeRead } from '@/api/endpoints'
import { applyAppBadge } from '@/notices/badge'

// NoticeItem 是页面上的一条提醒：REST 列表行或事件载荷归一成同一视图。
export interface NoticesEntry {
  id: string
  // kind 是提醒的类型封闭词汇（turn_finished、turn_failed、
  // permission_prompt_seen，票 P2-02）：收件箱卡片按它分派图标与文案。
  kind: string
  title: string
  body: string
  readAt: string | null
  createdAt: string
  sessionId: string
  // session 是提醒携带的会话摘要块（票 03/04）：null 表示旧服务端载荷
  // 没有该键，收件箱行的会话标签按“会话已清理”降级。
  session: NoticeSession | null
  // holdEndedAt 非空表示值守挂起因超时结束（“等待已结束”，ADR-0007）。
  holdEndedAt: string | null
  // seq 保序用：REST 来的行没有序号，记 -1（增量事件在前面插入）。
  seq: number
}

// noticeCap 是保存的提醒条数上限：收件箱只关心最近一段。
const noticeCap = 50

// syncAppBadge 把当前未读数写进 PWA 图标角标（票 P2-04）。store 的每次
// 增删改都走这里，保持角标与列表一致。
function syncAppBadge(items: NoticesEntry[]): void {
  applyAppBadge(items.filter((it) => it.readAt === null).length)
}

// NoticeUpdatePatch 是一条 notice.updated 事件的载荷补丁（票 08）：
// 键在事件载荷里出现才参与更新（undefined = 未提供，不覆盖现值；
// null = 显式清空）。
export interface NoticeUpdatePatch {
  readAt?: string | null
  holdEndedAt?: string | null
  session?: NoticeSession
}

interface NoticesState {
  items: NoticesEntry[]
  loading: boolean
  // updates 记录每条提醒最近收到过的 notice.updated 补丁（票 08）：
  // 列表条目按 ref_id 原地更新；提醒详情页要看的条目可能不在列表里
  //（推送深链直进），也按同一份补丁刷新挂起状态。
  updates: Record<string, NoticeUpdatePatch>
}

export const useNoticesStore = defineStore('notices', {
  state: (): NoticesState => ({ items: [], loading: false, updates: {} }),

  getters: {
    unreadCount: (state): number => state.items.filter((it) => it.readAt === null).length,
  },

  actions: {
    // load 拉取第一页提醒（新的在前）：收件箱挂载时调用。已加载过则
    // 跳过，避免每次回到收件箱都打一次接口。
    async load(force = false): Promise<void> {
      if (this.loading || (this.items.length > 0 && !force)) return
      this.loading = true
      try {
        const rows = await listNotices(1, noticeCap)
        this.items = rows.map(noticeEntryOf)
        syncAppBadge(this.items)
      } finally {
        this.loading = false
      }
    },

    // applyEvent 分发提醒事件：notice.created 插入新条目，notice.updated
    // 原地更新（票 08）；其它事件忽略。
    applyEvent(ev: StreamEvent): void {
      if (ev.type === StreamEventType.NoticeUpdated) {
        this.applyUpdatedEvent(ev)
        return
      }
      if (ev.type !== StreamEventType.NoticeCreated) return
      if (this.items.some((it) => it.id === ev.ref_id)) return
      const parsed = noticePayloadSchema.safeParse(ev.payload)
      const notice: NoticePayload = parsed.success ? parsed.data : {}
      const entry: NoticesEntry = {
        id: ev.ref_id,
        kind: notice.kind ?? '',
        title: notice.title ?? '',
        body: notice.body ?? '',
        readAt: null,
        createdAt: notice.created_at ?? ev.created_at,
        sessionId: notice.session_id ?? '',
        session: notice.session ?? null,
        holdEndedAt: notice.hold_ended_at ?? null,
        seq: ev.seq ?? 0,
      }
      this.items = [entry, ...this.items.filter((it) => it.id !== ev.ref_id)].slice(0, noticeCap)
      syncAppBadge(this.items)
      // 事件载荷只有摘要（不含加密正文）：补拉一次列表拿正文，收件箱
      // 卡片才不会是空壳。失败保留摘要，不影响“提醒已出现”。
      void this.load(true).catch(() => undefined)
    },

    // applyUpdatedEvent 处理 notice.updated（票 08，spec 4.7）：按 ref_id
    // 原地更新 readAt / holdEndedAt / session，不重拉列表；未知 id 不插入
    // 新条目（补丁仍记进 updates，详情页据此刷新）。载荷缺键不覆盖现值，
    // 显式 null 才清空；解析失败整条忽略，不让坏载荷污染列表。
    applyUpdatedEvent(ev: StreamEvent): void {
      const parsed = noticePayloadSchema.safeParse(ev.payload)
      if (!parsed.success) return
      const patch = noticeUpdatePatchOf(parsed.data)
      this.updates = { ...this.updates, [ev.ref_id]: { ...this.updates[ev.ref_id], ...patch } }
      const index = this.items.findIndex((it) => it.id === ev.ref_id)
      if (index < 0) return
      const current = this.items[index]
      if (current === undefined) return
      this.items[index] = {
        ...current,
        readAt: patch.readAt !== undefined ? patch.readAt : current.readAt,
        holdEndedAt: patch.holdEndedAt !== undefined ? patch.holdEndedAt : current.holdEndedAt,
        session: patch.session !== undefined ? patch.session : current.session,
      }
      syncAppBadge(this.items)
    },

    // markRead 标记一条提醒已读：先改本地（界面立即反馈），接口失败
    // 时回滚。未知 id 直接忽略。
    async markRead(id: string): Promise<void> {
      const target = this.items.find((it) => it.id === id)
      if (!target || target.readAt !== null) return
      const previous = target.readAt
      target.readAt = new Date().toISOString()
      syncAppBadge(this.items)
      try {
        await markNoticeRead(id)
      } catch {
        target.readAt = previous
        syncAppBadge(this.items)
      }
    },

    reset(): void {
      this.items = []
      this.loading = false
      this.updates = {}
      syncAppBadge(this.items)
    },
  },
})

// noticeUpdatePatchOf 从解析后的载荷取更新补丁：只在键存在时取值
//（undefined 表示载荷没带该键），session 恒带（摘要视图的会话块）。
function noticeUpdatePatchOf(payload: NoticePayload): NoticeUpdatePatch {
  const patch: NoticeUpdatePatch = {}
  if (payload.read_at !== undefined) patch.readAt = payload.read_at
  if (payload.hold_ended_at !== undefined) patch.holdEndedAt = payload.hold_ended_at
  if (payload.session !== undefined) patch.session = payload.session
  return patch
}

// noticeEntryOf 把 REST 列表行归一成条目视图。
function noticeEntryOf(row: NoticeItem): NoticesEntry {
  return {
    id: row.id,
    kind: row.kind,
    title: row.title,
    body: row.body,
    readAt: row.read_at,
    createdAt: row.created_at,
    sessionId: row.session_id,
    session: row.session ?? null,
    holdEndedAt: row.hold_ended_at ?? null,
    seq: -1,
  }
}
