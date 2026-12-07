// 收件箱“待处理”的分组纯逻辑（票 04，spec 4.2）：请求与值守等待卡片按
// 会话行 ID 聚成组。组序按组内最新条目时间倒序；组内先请求卡片（创建
// 时间倒序）后值守卡片。组件只渲染这里输出的组，不掺排序判定；J/K 的
// 显示顺序也由这里决定（组序 × 组内请求序）。
import type { RequestSummary } from '@/api/schema'
import type { NoticesEntry } from '@/stores/notices'
import { isHoldActive } from '@/notices/hold'

// InboxGroupSession 是组头会话标签需要的最小聚合：展示名（title 优先，
// spec 4.1）、短标识、子代理标记、状态徽标与会话是否还在（exists=false
// 只剩 id，界面降级为“会话已清理”，spec 9）。
export interface InboxGroupSession {
  id: string
  displayName: string
  shortKey: string
  subAgent: boolean
  state: string
  exists: boolean
}

// InboxGroup 是一组待处理：会话聚合信息 + 组内卡片（均已排好序）。
export interface InboxGroup {
  session: InboxGroupSession
  requests: RequestSummary[]
  stopPending: NoticesEntry[]
}

// GroupDraft 是组装期的中间态：只在本模块内存活，出口统一转成新的
// InboxGroup，输入数组全程不被改动。
interface GroupDraft {
  session: InboxGroupSession
  requests: RequestSummary[]
  stopPending: NoticesEntry[]
  latestAt: number
}

// timeOf 把 ISO 时间转毫秒；解析失败按 0（最旧），不让脏数据炸排序。
function timeOf(iso: string): number {
  const at = Date.parse(iso)
  return Number.isNaN(at) ? 0 : at
}

// compareByTimeDesc 通用比较器：时间倒序；时间相同时按 id 升序收尾，
// 让同时间条目的顺序与输入顺序无关、可复现（tie-break）。
function compareByTimeDesc<T>(time: (item: T) => string, id: (item: T) => string): (a: T, b: T) => number {
  return (a, b) => {
    const diff = timeOf(time(b)) - timeOf(time(a))
    if (diff !== 0) return diff
    const aId = id(a)
    const bId = id(b)
    return aId < bId ? -1 : aId > bId ? 1 : 0
  }
}

// compareGroups 组序：组内最新条目时间倒序；两组最新时间相同（例如
// 同一瞬间批量到达）时按会话行 ID 升序，顺序可复现。
function compareGroups(a: GroupDraft, b: GroupDraft): number {
  const diff = b.latestAt - a.latestAt
  if (diff !== 0) return diff
  return a.session.id < b.session.id ? -1 : a.session.id > b.session.id ? 1 : 0
}

// sessionOfRequest 从请求摘要的 session 块（票 02）取聚合信息：块恒带
// 完整元数据，展示名 title 优先、空则回退项目名（spec 4.1）。
function sessionOfRequest(req: RequestSummary): InboxGroupSession {
  return {
    id: req.session.id,
    displayName: req.session.title !== '' ? req.session.title : req.session.project_name,
    shortKey: req.session.short_key,
    subAgent: req.session.sub_agent,
    state: req.session.state,
    exists: true,
  }
}

// sessionOfNotice 从值守提醒的 session 块（票 03）取聚合信息：块不带
// state（状态徽标整块隐藏）；块缺失或 exists=false（会话行已被到期清理，
// spec 9）按“会话已清理”降级。分组键一律用提醒的 session_id。
function sessionOfNotice(entry: NoticesEntry): InboxGroupSession {
  const block = entry.session
  if (block === null || !block.exists) {
    return { id: entry.sessionId, displayName: '', shortKey: '', subAgent: false, state: '', exists: false }
  }
  return {
    id: entry.sessionId,
    displayName: block.display_name,
    shortKey: block.short_key,
    subAgent: block.sub_agent,
    state: '',
    exists: true,
  }
}

// ensureGroup 取到（或建出）会话所在的组；请求块比提醒块信息全（带
// state），后到的请求块覆盖先到的提醒块聚合。
function ensureGroup(drafts: Map<string, GroupDraft>, session: InboxGroupSession): GroupDraft {
  const existing = drafts.get(session.id)
  if (existing === undefined) {
    const fresh: GroupDraft = { session, requests: [], stopPending: [], latestAt: 0 }
    drafts.set(session.id, fresh)
    return fresh
  }
  if (session.state !== '' && existing.session.state === '') existing.session = session
  return existing
}

// buildInboxGroups 汇出收件箱的有序分组。子代理是独立会话行（spec 8.2
// 拍板）：按会话行 ID 分组天然让子代理独立成组，不需要特判。
export function buildInboxGroups(
  requests: readonly RequestSummary[],
  notices: readonly NoticesEntry[],
): InboxGroup[] {
  const drafts = new Map<string, GroupDraft>()

  for (const req of requests) {
    const draft = ensureGroup(drafts, sessionOfRequest(req))
    draft.requests = [...draft.requests, req]
    draft.latestAt = Math.max(draft.latestAt, timeOf(req.created_at))
  }

  for (const entry of notices) {
    // 值守等待卡片（ADR-0009/0012）：会话已知的、窗口未结束的
    // turn_finished。等待已结束或旧载荷没带会话的不进待处理。
    if (entry.sessionId === '' || !isHoldActive(entry)) continue
    const draft = ensureGroup(drafts, sessionOfNotice(entry))
    draft.stopPending = [...draft.stopPending, entry]
    draft.latestAt = Math.max(draft.latestAt, timeOf(entry.createdAt))
  }

  // 先排组序（需要 latestAt），再映射成对外的组对象：出口不含组装期的
  // 中间字段。
  return [...drafts.values()]
    .sort(compareGroups)
    .map((draft) => ({
      session: { ...draft.session },
      requests: [...draft.requests].sort(compareByTimeDesc((r) => r.created_at, (r) => r.id)),
      stopPending: [...draft.stopPending].sort(compareByTimeDesc((n) => n.createdAt, (n) => n.id)),
    }))
}
