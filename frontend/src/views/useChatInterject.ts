// 插话的 IO 编排（票 67，规划 §2 C9）：气泡列表（本机行上的全部指令）、
// 留话（签名信封 + POST /agent/sessions/interject）、撤销、结束等待、
// instruction.updated 原地替换与挂起提醒触发的详情静默重拉。请求与事件
// 载荷在这里收口；判定在 chatInterjectModel（纯函数，单测直连）。工作台
// 挂载时调用本组合式函数（setup 上下文）。
import { computed, ref, watch } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import { ApiError } from '@/api/client'
import { interject } from '@/api/agentInterject'
import { cancelInstruction, endNoticeHold, listInstructions } from '@/api/endpoints'
import { instructionSchema } from '@/api/schema'
import type { AgentProxy, Instruction, SessionDetail, StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import { interjectionItemsOf, interjectNoteKey } from '@/components/chatInterjectModel'
import type { InterjectionItem } from '@/components/chatInterjectModel'
import type { FollowTarget } from '@/components/chatViewModel'
import { interjectPayload } from '@/security/commandPayload'
import { commandAuth, proxySigningStateOf } from '@/security/sessionSigning'
import { SIGN_ACTION_INTERJECT } from '@/security/signing'
import type { Translate } from '@/components/chatWorkspaceModel'

export interface ChatInterjectDeps {
  detail: () => SessionDetail | null
  followTarget: () => FollowTarget
  proxies: () => readonly AgentProxy[]
  // chatReadOnly 页面是不是只读形态（工作台判定：非代理行或只读跟随行）。
  chatReadOnly: () => boolean
  t: Translate
  toast: (message: string) => void
  refreshDetail: () => Promise<void> | void
}

export interface ChatInterject {
  items: Ref<InterjectionItem[]>
  sending: Ref<boolean>
  ending: Ref<boolean>
  localSessionID: ComputedRef<string>
  // interjectable 页面行能不能插话：只读形态且详情 interject.enabled 是
  // 唯一判据（规划 §2 C10）。
  interjectable: ComputedRef<boolean>
  // interjectReason 没装 hook 的说明开关：只读跟随行（view_only）且同会话
  // 键没有 hook 本机行（enabled=false）→ 'no_hook'，其余 null。
  interjectReason: ComputedRef<'no_hook' | null>
  // noteKey 输入框说明行的文案键（空串不渲染说明行）：代理离线另算
  // noteOffline，其余按本机行状态（规划 §1.6，纯映射在 chatInterjectModel）。
  noteKey: ComputedRef<string>
  // disabled 插话输入端的禁用条件：没有本机行、或目标远程助手选不到/离线
  // （往返依赖在线的远程助手，ADR-0018；输入框保留，说明 noteOffline）。
  disabled: ComputedRef<boolean>
  // sentSeq 上次成功留话的序号（每次成功 +1）：输入框据此清空草稿，失败不动。
  sentSeq: Ref<number>
  send: (text: string) => Promise<void>
  revoke: (id: string) => Promise<void>
  endHold: () => Promise<void>
  onStreamEvent: (ev: StreamEvent) => void
  // touchesNotice 一条提醒事件是否关乎本机行或挂起提醒（挂起提醒挂在
  // 本机行上，跟随行页的行 ID 对不上）：工作台的轮次信号匹配把
  // notice.created/updated 的插话侧匹配委托给它（chatTurnSignals）。
  touchesNotice: (ev: StreamEvent) => boolean
}

export function useChatInterject(deps: ChatInterjectDeps): ChatInterject {
  const items = ref<InterjectionItem[]>([])
  const sending = ref(false)
  const ending = ref(false)
  const sentSeq = ref(0)

  // localSessionID 本机行 ID（指令挂在这里，见规划 §0 第 2 条）：详情的
  // interject 块给出；enabled=false 或非只读形态（块为 null）时为空——
  // 没有本机行就没有任何插话动作可做。
  const localSessionID = computed(() => {
    const gate = deps.detail()?.interject
    if (gate === null || gate === undefined || gate.enabled !== true) return ''
    return gate.local_session_id ?? ''
  })

  // interjectable / interjectReason：enabled 是唯一判据；enabled=false 只
  // 会出现在只读跟随行上（服务器对非只读代理行回 null 块），此时说明换
  // “没装 hook”。interjectable 同时供输入框的出现与动作块的紧凑形态用。
  const interjectable = computed(() => deps.chatReadOnly() && deps.detail()?.interject?.enabled === true)

  const interjectReason = computed<'no_hook' | null>(() => {
    const detail = deps.detail()
    const gate = detail?.interject
    return detail?.view_only === true && gate !== null && gate !== undefined && gate.enabled === false
      ? 'no_hook'
      : null
  })

  // load 拉本机行上的全部指令（含收件箱下的）：挂载与 local_session_id
  // 变化（详情静默重拉给出新块）时进行。失败保留旧气泡——气泡是辅助
  // 信息，不打断对话流；下一次事件会再补。
  async function load(): Promise<void> {
    const local = localSessionID.value
    if (local === '') {
      items.value = []
      return
    }
    try {
      items.value = interjectionItemsOf(await listInstructions(local))
    } catch {
      // 拉取失败静默：已有气泡保留，空列表也不进错误态。
    }
  }

  watch(localSessionID, () => {
    void load()
  }, { immediate: true })

  // offline 目标远程助手是否选不到/离线：往返（ADR-0018）与跟随同一前提。
  const offline = computed(() => {
    const target = deps.followTarget()
    if (target.state !== 'ready' || target.agentId === '') return true
    const proxy = deps.proxies().find((item) => item.agent_id === target.agentId)
    return proxy?.online !== true
  })

  const noteKey = computed(() => {
    if (localSessionID.value === '') return ''
    if (offline.value) return 'chatInterject.noteOffline'
    return interjectNoteKey(deps.detail()?.interject ?? null)
  })

  const disabled = computed(() => localSessionID.value === '' || offline.value)

  // mergeItem 把一条指令并进气泡列表：认识的 id 原地替换，新 id 追加
  // （全程新数组，不可变约定）。
  function mergeItem(created: Instruction): void {
    const next = interjectionItemsOf([created])[0]
    if (next === undefined) return
    items.value = items.value.some((it) => it.id === next.id)
      ? items.value.map((it) => (it.id === next.id ? next : it))
      : [...items.value, next]
  }

  // send 留一句话：签名判定与发消息同一套（blocked → toast 不发请求）；
  // 签名载荷与请求的 session_id 都用**本机行** ID（票 67 审查修复 4：服务器
  // 对本机行直接采用；若请求发页面行 ID，两次解析之间出现更新的本机行会
  // 导致验签失败）。正文先去首尾空白——载荷与请求体的 text 是服务器收到的
  // 原文（规划 §1.3）。成功把返回的指令并入气泡并推进 sentSeq（输入框据此
  // 清空）；失败 toast 服务端白话、sentSeq 不动（草稿保留）。
  async function send(rawText: string): Promise<void> {
    if (sending.value) return
    const text = rawText.trim()
    const local = localSessionID.value
    const detail = deps.detail()
    const agentId = deps.followTarget().agentId
    if (text === '' || local === '' || detail === null || agentId === '') return
    sending.value = true
    try {
      const proxy = deps.proxies().find((item) => item.agent_id === agentId)
      const signing = await proxySigningStateOf(proxy)
      if (signing.blocked) {
        deps.toast(deps.t(signing.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing'))
        return
      }
      const auth = await commandAuth(signing, SIGN_ACTION_INTERJECT, interjectPayload({ session_row_id: local, text }))
      const created = await interject({
        session_id: local,
        agent_id: agentId,
        text,
        ...(auth !== undefined ? { auth } : {}),
      })
      mergeItem(created)
      sentSeq.value += 1
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('chatInterject.failed'))
    } finally {
      sending.value = false
    }
  }

  // revoke 撤销一条排队中的插话：成功先本地转已撤销（instruction.updated
  // 随后到达时原地替换，幂等）；失败 toast，气泡保持原状态。
  async function revoke(id: string): Promise<void> {
    try {
      await cancelInstruction(id)
      items.value = items.value.map((it) => (it.id === id ? { ...it, status: 'cancelled' } : it))
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('chatInterject.failed'))
    }
  }

  // endHold 结束这次等待（ADR-0011，零改动接口）：挂起提醒 ID 来自详情
  // 的 interject.hold_notice_id；成功后静默重拉详情（横幅随 hold_until
  // 消失）。
  async function endHold(): Promise<void> {
    const holdNoticeID = deps.detail()?.interject?.hold_notice_id ?? null
    if (holdNoticeID === null || holdNoticeID === '' || ending.value) return
    ending.value = true
    try {
      await endNoticeHold(holdNoticeID)
      void deps.refreshDetail()
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('chatInterject.failed'))
    } finally {
      ending.value = false
    }
  }

  // applyInstructionUpdated 处理 instruction.updated：认识的 id 原地替换
  //（状态变化：排队中 → 已送达/已撤销/已过期）；不认识的 id 或坏载荷
  // 重拉列表对账。
  function applyInstructionUpdated(payload: unknown): void {
    const parsed = instructionSchema.safeParse(payload)
    if (!parsed.success) {
      void load()
      return
    }
    if (!items.value.some((it) => it.id === parsed.data.id)) {
      void load()
      return
    }
    mergeItem(parsed.data)
  }

  // noticeTouchesLocal（即返回值里的 touchesNotice）判断一条提醒事件是否
  // 关乎本机行：ref_id 是挂起提醒（hold_notice_id），或载荷里的会话指向
  // 本机行（挂起开始/结束各一条，详情的 hold_until/hold_notice_id 随之
  // 变化 → 静默重拉详情）。
  function noticeTouchesLocal(ev: StreamEvent): boolean {
    if (ev.type !== StreamEventType.NoticeCreated && ev.type !== StreamEventType.NoticeUpdated) return false
    const holdNoticeID = deps.detail()?.interject?.hold_notice_id ?? null
    if (holdNoticeID !== null && holdNoticeID !== '' && ev.ref_id === holdNoticeID) return true
    const local = localSessionID.value
    if (local === '') return false
    if (ev.payload === null || typeof ev.payload !== 'object') return false
    const payload = ev.payload as Record<string, unknown>
    const session = payload.session
    const sessionID =
      session !== null && typeof session === 'object' ? (session as Record<string, unknown>).id : payload.session_id
    return sessionID === local
  }

  // onStreamEvent 把一条序列事件交给插话状态机（工作台的事件循环逐条转交）。
  function onStreamEvent(ev: StreamEvent): void {
    if (ev.type === StreamEventType.InstructionUpdated) {
      applyInstructionUpdated(ev.payload)
      return
    }
    if (noticeTouchesLocal(ev)) void deps.refreshDetail()
  }

  return {
    items, sending, ending, localSessionID, interjectable, interjectReason, noteKey, disabled, sentSeq,
    send, revoke, endHold, onStreamEvent, touchesNotice: noticeTouchesLocal,
  }
}
