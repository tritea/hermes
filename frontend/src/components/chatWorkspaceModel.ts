// 对话工作台的纯逻辑（remote-agent 票 08）：会话行的展示名、状态徽标
// 文案键与远程来源判定。组件只渲染这里的结果，不掺判定分支；输入数组与
// 对象全程不被改动（不可变约定，单测钉住）。
import type { SessionSummary } from '@/api/schema'
import { formatRelative } from '@/utils/format'

// sessionDisplayName 会话行展示名（与组头/提醒行同一优先级，spec 4.1）：
// display_name 是后端派生的展示名（标题优先，恒带），直接用它；旧服务端
// 缺键时本地兜底：title → 项目名 → 会话 ID。
export function sessionDisplayName(session: SessionSummary): string {
  if (session.display_name !== '') return session.display_name
  if (session.title !== undefined && session.title !== '') return session.title
  if (session.project_name === undefined || session.project_name === '') return session.id
  return session.project_name
}

// stateLabelKey 状态徽标的 i18n 键：状态是封闭词汇（running/waiting/idle/
// ended）；缺键或未知取值返回 null，调用方不渲染徽标（比渲染原始状态串
// 诚实）。
export function stateLabelKey(state: string | undefined): string | null {
  if (state === undefined) return null
  const keys: Record<string, string> = {
    running: 'sessions.stateRunning',
    waiting: 'sessions.stateWaiting',
    idle: 'sessions.stateIdle',
    ended: 'sessions.stateEnded',
  }
  return keys[state] ?? null
}

// isRemoteSession 远程来源判定（remote-agent 票 04，spec 3.11）：source=
// agent 才标“远程”；缺键（旧服务端）解析为 hook，不标。
export function isRemoteSession(session: SessionSummary): boolean {
  return session.source === 'agent'
}

// RelativeLabel 把相对时间取值拼成文案：formatRelative 只给单位键与数字，
// 双语由 i18n 层负责；超过 24 小时（或解析失败）用回退的绝对文本。t 由
// 调用方传入，本模块不持有 i18n 实例（与 format.ts 同一分工）。
export type Translate = (key: string, params?: Record<string, unknown>) => string

export function relativeLabel(iso: string, now: Date, t: Translate): string {
  const rel = formatRelative(iso, now)
  if (rel.unit === 'justNow') return t('time.justNow')
  if (rel.unit === 'minutes') return t('time.minutesAgo', { n: rel.count })
  if (rel.unit === 'hours') return t('time.hoursAgo', { n: rel.count })
  return rel.text
}

// sessionActivityISO 列表行活动时间的取值（ui 评审修复 3）：last_event_at
// 优先，null/缺键回退 created_at——服务端的 agent 链路目前不回填
// last_event_at（恒为 null），只认它列表行就永远没有时间；两者都缺（更旧
// 的服务端）返回空串，调用方不渲染时间。输入对象不改动。
export function sessionActivityISO(session: SessionSummary): string {
  if (session.last_event_at !== undefined && session.last_event_at !== null) return session.last_event_at
  return session.created_at ?? ''
}
