// 票 68 统一对话的前端纯逻辑（规划 §3 C1.3、§1 第 3、4 条）：驱动状态词、
// 输入框形态、行视图与按 conversation_id 的合并。组件只渲染这里的结果；
// 输入数组与对象全程不被改动（不可变约定，单测钉住）。
import type { Conversation, ConversationDriver } from '@/api/conversationSchema'
import type { ResumableSession, SessionDetail } from '@/api/schema'
import { resumableShortKey, resumableTitle } from '@/components/agentPanelModel'
import type { SidebarRowView } from '@/components/chatSidebarModel'
import { relativeLabel, type Translate } from '@/components/chatWorkspaceModel'
import { conversationDisplayName } from '@/components/conversationName'
import { formatDate } from '@/utils/format'

// DRIVER_KEYS 驱动状态 → 文案键（规划 §2.6 的 chatConversation.state.*）。
const DRIVER_KEYS: Record<ConversationDriver, string> = {
  local_running: 'chatConversation.state.localRunning',
  local_waiting: 'chatConversation.state.localWaiting',
  web_running: 'chatConversation.state.webRunning',
  none: 'chatConversation.state.none',
}

// driverLabelKey 状态词的 i18n 键（规划 §3 C1.3）：四种驱动状态各一个键。
// 离线时电脑上的状态词照常（本机行状态与代理无关）；代理离线时网页行已被
// 服务端标结束，不会出现 web_running——防御性回退“没在跑”。离线说明另用
// chatConversation.stateOfflineNote（状态词不变，规划 §5.8）。
export function driverLabelKey(driver: ConversationDriver, agentOnline: boolean): string {
  if (!agentOnline && driver === 'web_running') return DRIVER_KEYS.none
  return DRIVER_KEYS[driver] ?? DRIVER_KEYS.none
}

// ComposerMode 输入框的四种形态（规划 §1 第 4 条）：interject=留话（电脑上
// 在跑或在等你回话）；send=直接发（网页上在跑）；continue_web=在网页上继续
// （都没在跑且能接着跑）；none=没有可用助手，不能继续。
export type ComposerMode = 'interject' | 'send' | 'continue_web' | 'none'

// composerModeOf 仅留给旧服务端 legacy 分支的旧形态判定（票 73 统一输入
// 后不再作为新服务端的输入框形态：新服务端始终是同一个 ChatComposer，由
// 服务器选路）。只看服务器算的 driver.state 与归属信息；没有 conversation
// 块（旧服务端）无法判定，返回 none。none 的最后一种情形是既没有网页行也
// 没有可用助手（规划 §3 C1.3）。
export function composerModeOf(detail: Pick<SessionDetail, 'conversation'>): ComposerMode {
  const conv = detail.conversation
  if (conv === null || conv === undefined) return 'none'
  const state = conv.driver.state
  if (state === 'local_running' || state === 'local_waiting') return 'interject'
  if (state === 'web_running') return 'send'
  if (conv.web_session_id !== null || conv.agent_id !== null) return 'continue_web'
  return 'none'
}

// timeParts 时间取值：空串不渲染；悬停给绝对时刻（与既有列表行同一契约）。
function timeParts(iso: string, now: Date, t: Translate): { time: string; timeTitle: string } {
  if (iso === '') return { time: '', timeTitle: '' }
  return { time: relativeLabel(iso, now, t), timeTitle: formatDate(iso) }
}

// conversationActivityISO 对话行的时间取值：driver.updated_at 是服务器算的
// 三者最大值；缺键（旧服务端）回退 created_at。
function conversationActivityISO(conv: Conversation): string {
  return conv.driver.updated_at !== '' ? conv.driver.updated_at : conv.created_at
}

// conversationTitle 对话行标题（票 72 统一规则）：显式标题 → last_prompt
// （最近一条用户提问）→ 电脑上同一条记录的第一句话摘要 → “未命名对话”。
// 项目名不当标题。只在电脑上的条目走 resumableTitle，没有 last_prompt。
function conversationTitle(conv: Conversation, firstMessage: string, t: Translate): string {
  const fallback = firstMessage !== '' ? firstMessage : t('agentPanel.untitledSession')
  return conversationDisplayName({ title: conv.title, lastPrompt: conv.last_prompt, fallback })
}

// ConversationRowView 在 SidebarRowView 上带出驱动状态（规划 §3 C2 给
// SidebarRowView 补 driver 字段；运行时先带上，C2 接手时字段已在）。
type ConversationRowView = SidebarRowView & { driver: ConversationDriver }

// conversationRowView 一条已知对话的行视图（替代 knownRow 对代理字段的
// 依赖）：active（活跃圆点）看 driver.state 是否非 none；cancellable（行级
// 停止）只看 web_running；onComputer 看是否匹配到扫描条目。标题与时间沿用
// 列表行的口径。
export function conversationRowView(
  conv: Conversation,
  matched: ResumableSession | undefined,
  now: Date,
  t: Translate,
): SidebarRowView {
  const { time, timeTitle } = timeParts(conversationActivityISO(conv), now, t)
  const driver = conv.driver.state
  const row: ConversationRowView = {
    key: `known-${conv.id}`,
    kind: 'known',
    id: conv.id,
    title: conversationTitle(conv, matched?.summary ?? '', t),
    summary: matched?.summary ?? '',
    shortKey: conv.short_key,
    showKey: false, // 同名判定在 mergeConversationRows 里按整表补
    state: conv.state,
    active: driver !== 'none',
    onlyComputer: false,
    onComputer: matched !== undefined,
    cancellable: driver === 'web_running',
    time,
    timeTitle,
    known: conv,
    resumable: matched ?? null,
    driver,
    agentOnline: conv.driver.agent_online,
  }
  return row
}

// byCreatedDesc 电脑条目排序：最近创建的在前，并列按会话 ID（输出确定）。
function byCreatedDesc(a: ResumableSession, b: ResumableSession): number {
  const ta = Date.parse(a.created_at ?? '')
  const tb = Date.parse(b.created_at ?? '')
  const va = Number.isNaN(ta) ? 0 : ta
  const vb = Number.isNaN(tb) ? 0 : tb
  return vb - va || (a.session_id < b.session_id ? -1 : a.session_id > b.session_id ? 1 : 0)
}

// computerRowView 只在电脑上有记录的行（没有 conversation_id 的扫描条目）：
// 没有 Hermes 会话行 ID，点开时建只读跟随行（规划 §1 第 6 条）。形态与旧
// computerRow 一致。
function computerRowView(item: ResumableSession, now: Date, t: Translate): ConversationRowView {
  const { time, timeTitle } = timeParts(item.created_at ?? '', now, t)
  return {
    key: `computer-${item.session_id}`,
    kind: 'computer',
    id: item.session_id,
    title: resumableTitle(item, t),
    summary: item.summary ?? '',
    shortKey: resumableShortKey(item.session_id),
    showKey: false, // 同名判定在 mergeConversationRows 里按整表补
    state: '',
    active: false,
    onlyComputer: true,
    onComputer: false,
    cancellable: false,
    time,
    timeTitle,
    known: null,
    resumable: item,
    driver: 'none',
    // 电脑条目没有服务器的驱动块；状态词固定为“没在跑”，在线标记不参与。
    agentOnline: false,
  }
}

// mergeConversationRows 合成一个文件夹的行（替代 folderRows 的会话键匹配，
// 规划 §3 C1.3）：已知对话行按传入顺序在前（接口已按 updated_at 倒序），
// 扫描条目按 conversation_id 并到对应行上；没有 conversation_id 的条目成
// “只在电脑上”的电脑行，按创建时间倒序在后。有 conversation_id 但不在
// 本页行里的条目丢弃（它属于已知对话，不能冒充只在电脑上）。
// 同名标题整表标 showKey。全部新对象/新数组，输入不被改动。
export function mergeConversationRows(
  rows: readonly Conversation[],
  page: readonly ResumableSession[],
  now: Date,
  t: Translate,
): SidebarRowView[] {
  const byConversation = new Map<string, ResumableSession>()
  for (const item of page) {
    if (item.conversation_id !== null && item.conversation_id !== undefined && item.conversation_id !== '') {
      byConversation.set(item.conversation_id, item)
    }
  }
  const knownRows = rows.map((conv) => conversationRowView(conv, byConversation.get(conv.id), now, t))
  const computerRows = page
    .filter((item) => item.conversation_id === null || item.conversation_id === undefined || item.conversation_id === '')
    .sort(byCreatedDesc)
    .map((item) => computerRowView(item, now, t))
  const merged: ConversationRowView[] = [...(knownRows as ConversationRowView[]), ...computerRows]
  const titleCounts = new Map<string, number>()
  for (const row of merged) titleCounts.set(row.title, (titleCounts.get(row.title) ?? 0) + 1)
  return merged.map((row) => ({
    ...row,
    showKey: row.shortKey !== '' && (titleCounts.get(row.title) ?? 0) > 1,
  }))
}