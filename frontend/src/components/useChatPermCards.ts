// 对话内权限卡的 IO 编排（remote-agent 票 09）：pending 拉取、事件并卡、
// 就地决策与痕迹拉取。数组操作在 chatPermissions.ts（纯函数，单测钉住），
// 这里只做请求与事件载荷到视图状态的编排；SessionChatPanel 挂载时调用
// 本组合式函数（setup 上下文）。
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { getRequestDetail, getSettings, listRequestsHistory, submitDecision } from '@/api/endpoints'
import type { DecisionBody } from '@/api/endpoints'
import { parseContentView } from '@/api/requestContent'
import { requestSummarySchema } from '@/api/schema'
import type { RequestSummary } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'
import type { ChatPermCard, ChatPermTrace, ChallengeState } from '@/components/chatPermissions'
import type { AgentChallenge } from '@/api/schema'
import { signApproval, verifyPermissionRequest } from '@/security/signing'
import { getPairedProxy } from '@/security/pairing'

import {
  markPermDecided,
  permDecidedStatusOf,
  removePermCard,
  toPermTraces,
  upsertPermCard,
} from '@/components/chatPermissions'

// PERM_TRACE_LIMIT 是消息流里历史决策痕迹的上限（2026-12-12 场景 A）：
// 只回放最近 5 条，更早的过程让位给请求历史页。
export const PERM_TRACE_LIMIT = 5

// useChatPermCards 的入参：sessionIDs 取值函数（页面所属对话的成员行 ID
// 集合，票 68：电脑上跑时审批落在本机行，网页跑时落在网页行）。
export interface PermCardsDeps {
  sessionIDs: () => readonly string[]
}

// uniqueIDs 成员行去重（空串剔除，保持顺序）。
function uniqueIDs(ids: readonly string[]): string[] {
  const out: string[] = []
  for (const id of ids) {
    if (id !== '' && !out.includes(id)) out.push(id)
  }
  return out
}

// pendingSort 跨成员行合并后的待审批卡全局顺序：等待截止早的在前（没有
// wait_until 的排后），再按创建时间、id（输出确定）。
function sortPending(items: RequestSummary[]): RequestSummary[] {
  return [...items].sort((a, b) => {
    const aw = a.wait_until ?? ''
    const bw = b.wait_until ?? ''
    if (aw !== bw) {
      if (aw === '') return 1
      if (bw === '') return -1
      return aw.localeCompare(bw)
    }
    return a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id)
  })
}

// sortTraces 跨成员行合并后的痕迹全局顺序：最新的在前（服务端单行查询也
// 按 created_at DESC），同刻按 id 倒序；调用方按上限截取。
function sortTraces(items: RequestSummary[]): RequestSummary[] {
  return [...items].sort((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id))
}

export function useChatPermCards(deps: PermCardsDeps) {
  const { t } = useI18n({ useScope: 'global' })

  const permCards = ref<ChatPermCard[]>([])
  const permTraces = ref<ChatPermTrace[]>([])
  // denyOnTimeout 是用户设置里的超时兜底开关：卡上的“约 N 秒后自动拒绝”
  // 提示只在开启时出现（关闭时超时只是放行沉默，不该吓用户）。读设置失败
  // 按开启收——超时拒绝是多数部署的默认语义。
  const denyOnTimeout = ref(true)

  // pendingPermCards 是底部卡区的卡（位置固定）：已决策的卡离开这里，
  // 进入时间线随流上滚。
  const pendingPermCards = computed(() => permCards.value.filter((card) => card.status === 'pending'))

  // fetchPermContent 拉一次请求详情取工具输入的代码块文本：permission 的
  // content 是保留原样的 tool_input，Bash 拆 command 单独成块；解析失败退
  // 回原样 JSON。失败静默（卡上还有摘要行兜底），不打断对话流。
  async function fetchPermContent(requestID: string): Promise<void> {
    try {
      const detail = await getRequestDetail(requestID)
      const view = parseContentView(detail.kind, detail.content)
      const text = view.permission?.bash?.command ?? view.rawText
      // 票 24（方向 2）：带挑战时用本地保存的代理公钥验签——失败即标红并
      // 禁用批准（Deny 永远可用）。
      const challenge = detail.agent_challenge as AgentChallenge | null | undefined
      const state = challenge == null ? undefined : await challengeStateOf(challenge, requestID, detail.session.id, detail.tool_name)
      permCards.value = permCards.value.map((card) =>
        card.id === requestID
            ? {
                ...card,
                contentText: text,
                challenge: challenge ?? undefined,
                challengeState: state,
                toolInput: detail.content ?? undefined,
                // 票 27：本机判定的风险分级（red 显示醒目警示条）。
                agentRisk: detail.agent_risk,
                // 票 28：只有远程助手会话的权限请求才显示“不再询问”。
                agentSession: detail.token.purpose === 'agent',
              }
            : card,
      )
    } catch {
      // 正文拉不到就停留在摘要：卡片的主职能（批准/拒绝）不受影响。
    }
  }

  // challengeStateOf 判定代理挑战的本地验签结果：未配对 → no_pairing；
  // 已配对但验签失败 → invalid；通过 → verified。验签用的行 ID 是请求
  // 自己所属的行（item.session.id，票 68 起不再用页面行 ID）。
  async function challengeStateOf(challenge: AgentChallenge, requestID: string, sessionRowID: string, toolName: string): Promise<ChallengeState> {
    if (challenge.proxy_fp === '' || challenge.proxy_sig === '') return 'verified'
    const record = await getPairedProxy(challenge.proxy_fp)
    if (record === undefined) return 'no_pairing'
    try {
      const detail = await getRequestDetail(requestID)
      const ok = await verifyPermissionRequest(challenge.proxy_fp, challenge, sessionRowID, toolName, detail.content)
      return ok ? 'verified' : 'invalid'
    } catch {
      return 'invalid'
    }
  }

  // belongsToConversation 请求所属的行是否是这条对话的成员行。
  function belongsToConversation(sessionID: string): boolean {
    return deps.sessionIDs().includes(sessionID)
  }

  // addPermCard 从事件载荷收一张卡：载荷先过 requestSummarySchema（服务端
  // 摘要视图，带 session 块），会话行不在成员集合返回——错误/别人的载荷
  // 不触发 UI。卡只管权限类（question/plan 走收件箱，票 09 范围）。
  function addPermCard(payload: unknown): void {
    const parsed = requestSummarySchema.safeParse(payload)
    if (!parsed.success) return
    const item = parsed.data
    if (!belongsToConversation(item.session.id)) return
    if (item.kind !== 'permission') return
    if (permDecidedStatusOf(item.status) !== null) return // 只收 pending
    permCards.value = upsertPermCard(permCards.value, item)
    void fetchPermContent(item.id)
  }

  // onPermUpdated 处理 request.updated：还在 pending 就刷新剩余窗口；离开
  // pending 就把卡转已决策态（本地决策先行的场合这里是对账，幂等）。
  function onPermUpdated(payload: unknown): void {
    const parsed = requestSummarySchema.safeParse(payload)
    if (!parsed.success) return
    const item = parsed.data
    if (!belongsToConversation(item.session.id)) return
    const decided = permDecidedStatusOf(item.status)
    if (decided === null) {
      permCards.value = upsertPermCard(permCards.value, item)
      return
    }
    permCards.value = markPermDecided(permCards.value, item.id, decided)
  }

  // decidePerm 提交一次就地决策：成功本地先转已决策态（request.updated 随
  // 后到达时 markPermDecided 幂等收尾）；409 说明请求已被别处处理——重读
  // 详情按真实终态落卡，读不到就收走卡片；其余失败轻提示并复位在途标记。
  async function decidePerm(card: ChatPermCard, body: DecisionBody): Promise<void> {
    // 票 24：代理发过挑战时，批准必须带上本机签名；验签失败/未配对不批准
    // （Deny 永远放行——止损不需要签名）。
    let outgoing = body
    if (body.type === 'allow' && card.challenge !== undefined) {
      if (card.challengeState !== 'verified') {
        showToast(t('sessions.chatPermUnverified'))
        return
      }
      try {
        const approval = await signApproval(card.challenge.proxy_fp, card.challenge, card.toolName, card.toolInput ?? {})
        // 票 28：签名串不变；“不再询问”只是决策体上的附加标记。
        outgoing = body.remember_tool === true
          ? { type: 'allow', approval, remember_tool: true }
          : { type: 'allow', approval }
      } catch {
        showToast(t('sessions.chatPermUnverified'))
        return
      }
    }
    const remembers = body.type === 'allow' && body.remember_tool === true
    permCards.value = permCards.value.map((it) =>
      it.id === card.id ? { ...it, deciding: true, rememberTool: it.rememberTool === true || remembers } : it,
    )
    try {
      const result = await submitDecision(card.id, outgoing)
      permCards.value = markPermDecided(permCards.value, card.id, permDecidedStatusOf(result.status) ?? 'handled')
    } catch (err) {
      if (err instanceof ApiError && err.code === 'request_not_pending') {
        try {
          const detail = await getRequestDetail(card.id)
          permCards.value = markPermDecided(permCards.value, card.id, permDecidedStatusOf(detail.status) ?? 'handled')
        } catch {
          permCards.value = removePermCard(permCards.value, card.id)
        }
        showToast(t('sessions.chatPermConflict'))
        return
      }
      permCards.value = permCards.value.map((it) => (it.id === card.id ? { ...it, deciding: false } : it))
      showToast(err instanceof ApiError ? err.message : t('sessions.chatPermDecideFailed'))
    }
  }

  // loadPermCards 挂载时拉本对话成员行的 pending 权限（场景 A：离开后回来，
  // 卡还在；票 68：对集合里每个行 ID 各查一次，先合并去重再按时间全局
  // 排序）。单个行查询失败静默：对话流的主职能（消息）不依赖它们，下一条
  // request 事件会再来。
  async function loadPermCards(): Promise<void> {
    const seen = new Set(permCards.value.map((card) => card.id))
    const byID = new Map<string, RequestSummary>()
    for (const sessionID of uniqueIDs(deps.sessionIDs())) {
      try {
        const { items } = await listRequestsHistory({ status: 'pending', session_id: sessionID, kind: 'permission', limit: 50, page: 1 })
        for (const item of items as RequestSummary[]) {
          if (item.kind !== 'permission') continue
          if (seen.has(item.id) || byID.has(item.id)) continue
          byID.set(item.id, item)
        }
      } catch {
        // 这一行的挂载拉取失败不进错误态。
      }
    }
    for (const item of sortPending([...byID.values()])) {
      permCards.value = upsertPermCard(permCards.value, item)
      void fetchPermContent(item.id)
    }
  }

  // loadPermTraces 拉近期已终态的权限做消息流痕迹（上限 5 条，场景 A；票 68：
  // 成员行各查一次，先合并去重再按创建时间全局倒序取最新 5 条）。
  async function loadPermTraces(): Promise<void> {
    const byID = new Map<string, RequestSummary>()
    for (const sessionID of uniqueIDs(deps.sessionIDs())) {
      try {
        const { items } = await listRequestsHistory({
          status: 'done',
          session_id: sessionID,
          kind: 'permission',
          limit: PERM_TRACE_LIMIT,
          page: 1,
        })
        for (const item of items) {
          if (!byID.has(item.id)) byID.set(item.id, item)
        }
      } catch {
        // 痕迹是辅助信息：单行失败不打断面板。
      }
    }
    permTraces.value = toPermTraces(sortTraces([...byID.values()]).slice(0, PERM_TRACE_LIMIT))
  }

  // loadDenyPolicy 读用户设置的超时兜底开关（失败按开启收，见上）。
  async function loadDenyPolicy(): Promise<void> {
    try {
      const settings = await getSettings()
      denyOnTimeout.value = settings.deny_on_timeout
    } catch {
      denyOnTimeout.value = true
    }
  }

  // onStreamEvent 把一条序列事件交给卡状态机（request.created/updated）。
  function onStreamEvent(ev: StreamEvent): void {
    if (ev.type === StreamEventType.RequestCreated) addPermCard(ev.payload)
    if (ev.type === StreamEventType.RequestUpdated) onPermUpdated(ev.payload)
  }

  return {
    permCards,
    permTraces,
    denyOnTimeout,
    pendingPermCards,
    decidePerm,
    loadPermCards,
    loadPermTraces,
    loadDenyPolicy,
    onStreamEvent,
    // pendingCount 供父层“等待审批”徽标消费（watch 由面板接 emit）。
    pendingCount: computed(() => permCards.value.filter((card) => card.status === 'pending').length),
    watchPendingCount: (onChange: (count: number) => void) => {
      watch(() => permCards.value.filter((card) => card.status === 'pending').length, onChange)
    },
  }
}
