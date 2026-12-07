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

interface NoticesState {
  items: NoticesEntry[]
  loading: boolean
}

export const useNoticesStore = defineStore('notices', {
  state: (): NoticesState => ({ items: [], loading: false }),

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

    // applyEvent 处理 notice.created：按 ref_id 去重并插到最前（事件按
    // 序号到达，增量总是更新近）。
    applyEvent(ev: StreamEvent): void {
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
        seq: ev.seq,
      }
      this.items = [entry, ...this.items.filter((it) => it.id !== ev.ref_id)].slice(0, noticeCap)
      syncAppBadge(this.items)
      // 事件载荷只有摘要（不含加密正文）：补拉一次列表拿正文，收件箱
      // 卡片才不会是空壳。失败保留摘要，不影响“提醒已出现”。
      void this.load(true).catch(() => undefined)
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
      syncAppBadge(this.items)
    },
  },
})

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
