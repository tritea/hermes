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

// —— 会话列表层级化（票 13，spec 决策 19）：按文件夹（cwd）分组 ——
// 分组是纯前端投影：不新增请求、不改 REST 契约（列表视图的 cwd/token_name
// 已在字段里，读码确认过），组件只渲染这里的结果。

// SessionGroup 是会话列表的一个分组：key 是目录路径（分组与折叠的记忆键），
// label 是组头文案（路径末段/项目名），rows 是组内按最近活动倒序的会话。
export interface SessionGroup {
  key: string
  label: string
  rows: SessionSummary[]
}

// sessionGroupKey 分组键：cwd 优先（目录路径语义）；旧服务端缺 cwd 回退
// 项目名；都缺给空串（调用方用兜底文案渲染组头）。输入对象不改动。
export function sessionGroupKey(session: SessionSummary): string {
  if (session.cwd !== undefined && session.cwd !== '') return session.cwd
  if (session.project_name !== undefined && session.project_name !== '') return session.project_name
  return ''
}

// groupLabel 组头文案：目录路径取末段（Windows/Unix 分隔符都认；纯文件名
// 段之外的部分交给 title 提示完整路径——组件负责），项目名兜底时键本身就是
// 展示文案，空串返回空串（组头走 i18n 兜底）。
export function groupLabel(key: string): string {
  if (key === '') return ''
  const segments = key.split(/[\\/]/).filter((segment) => segment !== '')
  const last = segments.at(-1)
  return last === undefined ? key : last
}

// activityValue 活动时刻的毫秒值：sessionActivityISO 解析不出（或都缺）
// 返回 0——排序沉底，不参与“最新活动”竞争。
function activityValue(session: SessionSummary): number {
  const iso = sessionActivityISO(session)
  if (iso === '') return 0
  const parsed = Date.parse(iso)
  return Number.isNaN(parsed) ? 0 : parsed
}

// byActivityDesc 组内/组间共用的排序：最近活动倒序；并列按 id 字典序，
// 保证输出确定（输入顺序不参与，刷新不抖动）。
const byActivityDesc = (a: SessionSummary, b: SessionSummary): number =>
  activityValue(b) - activityValue(a) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0)

// groupSessions 按文件夹分组（票 13）：单次遍历装桶（桶序先按首次出现，
// 之后重排），组内与组间都按最近活动倒序（byActivityDesc）。全部新对象、
// 新数组：输入数组与对象不被改动（不可变约定）。
export function groupSessions(sessions: SessionSummary[]): SessionGroup[] {
  const buckets = new Map<string, SessionSummary[]>()
  for (const session of sessions) {
    const key = sessionGroupKey(session)
    const bucket = buckets.get(key)
    if (bucket === undefined) buckets.set(key, [session])
    else bucket.push(session)
  }
  const groups = [...buckets.entries()].map(([key, rows]) => ({
    key,
    label: groupLabel(key),
    rows: [...rows].sort(byActivityDesc),
  }))
  // 组间按组内最新活动倒序；并列按组键字典序，输出确定。
  const newestOf = (group: (typeof groups)[number]): number =>
    group.rows.length > 0 ? activityValue(group.rows[0]!) : 0
  return groups.sort((a, b) => newestOf(b) - newestOf(a) || (a.key < b.key ? -1 : a.key > b.key ? 1 : 0))
}
