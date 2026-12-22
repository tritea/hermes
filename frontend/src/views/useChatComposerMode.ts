// 票 73：对话页统一发话编排（计划 §1.3/§1.5）——一个输入框，服务器按对话的
// “谁在驱动”选路。say(text) 先建跟随行（缺网页行时）、构造 send_auth 与
// interject_auth 两份签名（各绑对应帧载荷）、请求体带 local_session_id，调
// POST /agent/conversations/{id}/say，按回应 route 返回 SayOutcome：指令路径
// （inbox/queued）把 instruction 交给 onInstruction 并入气泡并静默重拉详情；
// 网页路径（web_direct/web_resume）把 route 返回给面板写到回显上，web_resume
// 等 view_only 变假后写回详情。旧服务端（conversation 为空）保留 legacy 分支：
// 旧 messages 接口与既有 sendInterjection。isCurrentRow 按成员行集合匹配事件。
import { computed, onScopeDispose, ref, watch } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import { ApiError } from '@/api/client'
import { followLocalSession } from '@/api/agentFollow'
import { interruptSession, sendSessionMessage } from '@/api/endpoints'
import { sayConversation } from '@/api/say'
import type { SayInput } from '@/api/say'
import { requestSummarySchema, StreamEventType } from '@/api/schema'
import type { AgentProxy, Instruction, SessionDetail, StreamEvent } from '@/api/schema'
import type { SayRoute } from '@/api/conversationSchema'
import { rejectionOf } from '@/components/agentRejections'
import { isInstructionRoute } from '@/components/chatSayRoute'
import { composerModeOf } from '@/components/conversationModel'
import type { ComposerMode } from '@/components/conversationModel'
import type { FollowTarget } from '@/components/chatViewModel'
import type { Translate } from '@/components/chatWorkspaceModel'
import { InterjectBlockedError, sendInterjection } from '@/components/interjectSend'
import { interjectPayload, modelForWire, sendPayload } from '@/security/commandPayload'
import { commandAuth } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'
import { SIGN_ACTION_INTERJECT, SIGN_ACTION_SEND } from '@/security/signing'
import { waitForWritableDetail } from '@/views/useChatViewFollow'

// SayOutcome 一次统一发话的结果：ok 是否成功；route 是服务器回应的路由
// （空串 = 旧服务端/未知词，不渲染标注）；instruction 仅指令路径回应带指令
// 对象时存在（与交给 onInstruction 的是同一份）。
export interface SayOutcome {
  ok: boolean
  route: SayRoute | ''
  instruction?: Instruction
}

export interface ChatComposerModeDeps {
  detail: () => SessionDetail | null
  // sessionID 当前地址上的行 ID（等 view_only 变假时确认仍停在同一页）。
  sessionID: () => string
  proxies: () => readonly AgentProxy[]
  signing: () => ProxySigningState
  followTarget: () => FollowTarget
  t: Translate
  toast: (message: string) => void
  // onFollowed 跟随行建好后把 ID 交给页面（消息源立即切到跟随行）。
  onFollowed: (id: string) => void
  // applyDetail 等 view_only 变假后把可写详情写回页面。
  applyDetail: (detail: SessionDetail) => void
  // onInstruction 指令路径回应里的指令交给页面并入气泡列表（票 73）。
  onInstruction?: (instruction: Instruction) => void
  // refreshDetail 指令路径成功后静默重拉详情（新本机行/挂起状态可能刚变）。
  refreshDetail?: () => Promise<void> | void
  // sendWithEcho 工作台的发送通道：把回显与异步拒绝/重发交给面板处理
  // （缺省直接走 say，不做回显）。返回 SayOutcome。
  sendWithEcho?: (text: string, send: (text: string) => Promise<SayOutcome>) => Promise<SayOutcome>
}

export interface ChatComposerMode {
  // composerMode 旧输入框形态（deprecated：票 73 起统一输入框不再按形态
  // 分叉；仅旧服务端 legacy 分支内部使用，保留导出供过渡期测试）。
  composerMode: ComputedRef<ComposerMode>
  // webSessionID 网页行 ID（= conversation.web_session_id）；没有为空串。
  webSessionID: ComputedRef<string>
  // permSessionIDs 成员行 ID 集合（审批卡与事件按集合匹配）。
  permSessionIDs: ComputedRef<string[]>
  rowIDs: ComputedRef<ReadonlySet<string>>
  // isCurrentRow 事件的会话行是否属于这条对话的成员行集合。
  isCurrentRow: (ev: StreamEvent) => boolean
  // sending 发送请求在途（发送键加载态/禁用）。
  sending: Ref<boolean>
  // draft 输入框草稿；submit 提交草稿（成功清空）；stop 打断当前生成。
  draft: Ref<string>
  submit: () => Promise<void>
  stop: () => Promise<void>
  // say 统一发话（票 73）：服务器选路，返回 SayOutcome。
  say: (text: string) => Promise<SayOutcome>
}

// claudeSessionIDOf 宽松取载荷里的 claude_session_id。
function claudeSessionIDOf(payload: unknown): string {
  if (payload === null || typeof payload !== 'object') return ''
  const value = (payload as Record<string, unknown>).claude_session_id
  return typeof value === 'string' ? value : ''
}

// noticeSessionIDOf 宽松取提醒载荷里的 session.id。
function noticeSessionIDOf(payload: unknown): string {
  if (payload === null || typeof payload !== 'object') return ''
  const session = (payload as Record<string, unknown>).session
  if (session === null || typeof session !== 'object') return ''
  const id = (session as Record<string, unknown>).id
  return typeof id === 'string' ? id : ''
}

// webRowIDOf 发送目标网页行 ID：先取 conversation.web_session_id；旧服务端
// 缺块时浏览器来源的页面行回退自身行 ID（本机行没有网页行时为空）。
function webRowIDOf(detail: SessionDetail): string {
  const convID = detail.conversation?.web_session_id ?? ''
  if (convID !== '') return convID
  return detail.source === 'agent' ? detail.id : ''
}

// composerModeFor 按详情取输入框形态：有 conversation 块时按服务器判定；
// 旧服务端缺块时按旧字段推导（代理行直接发；本机行/只读跟随行可插话则留话，
// 否则给“在网页上继续”的继续入口），不再一律显示“没有可用助手”。
function composerModeFor(detail: SessionDetail): ComposerMode {
  if (detail.conversation !== null && detail.conversation !== undefined) return composerModeOf(detail)
  if (detail.source !== 'agent' || detail.view_only === true) {
    return detail.interject?.enabled === true ? 'interject' : 'continue_web'
  }
  return 'send'
}

export function useChatComposerMode(deps: ChatComposerModeDeps): ChatComposerMode {
  const sending = ref(false)
  const draft = ref('')
  // extraRowIDs 跟随行刚建出、详情尚未刷新时立即并入成员行集合的 ID。
  const extraRowIDs = ref<string[]>([])
  watch(
    () => deps.sessionID(),
    () => {
      extraRowIDs.value = []
    },
  )
  let active = true
  onScopeDispose(() => {
    active = false
  })

  const composerMode = computed<ComposerMode>(() => {
    const detail = deps.detail()
    if (detail === null) return 'none'
    return composerModeFor(detail)
  })

  const webSessionID = computed(() => deps.detail()?.conversation?.web_session_id ?? '')

  // permSessionIDs 成员行 ID 去重集合：网页行、本机行、服务的 row_ids 与
  // 刚建好的跟随行；旧服务端缺块回退页面行与跟随行 ID。
  const permSessionIDs = computed<string[]>(() => {
    const detail = deps.detail()
    if (detail === null) return []
    const ids: string[] = []
    const add = (id: string | null | undefined): void => {
      if (id !== null && id !== undefined && id !== '' && !ids.includes(id)) ids.push(id)
    }
    const conv = detail.conversation
    if (conv !== null && conv !== undefined) {
      add(conv.web_session_id)
      add(conv.local_session_id)
      for (const id of conv.row_ids) add(id)
    }
    add(detail.id)
    add(detail.follow_session_id)
    for (const id of extraRowIDs.value) add(id)
    return ids
  })

  const rowIDs = computed<ReadonlySet<string>>(() => new Set(permSessionIDs.value))

  // isCurrentRow 事件是否关乎这条对话：消息/结束看行 ID，拒绝与审批看
  // 载荷里的会话行 ID，提醒看载荷里的 session.id。
  function isCurrentRow(ev: StreamEvent): boolean {
    const ids = rowIDs.value
    if (ids.size === 0) return false
    if (ev.type === StreamEventType.AgentMessage || ev.type === StreamEventType.AgentSessionEnded) {
      return ids.has(ev.ref_id) || ids.has(claudeSessionIDOf(ev.payload))
    }
    if (ev.type === StreamEventType.AgentMessageRejected || ev.type === StreamEventType.AgentSessionRejected) {
      const rejection = rejectionOf(ev.payload)
      return rejection !== null && ids.has(rejection.sessionID)
    }
    if (ev.type === StreamEventType.RequestCreated || ev.type === StreamEventType.RequestUpdated) {
      const parsed = requestSummarySchema.safeParse(ev.payload)
      return parsed.success && ids.has(parsed.data.session.id)
    }
    if (ev.type === StreamEventType.NoticeCreated || ev.type === StreamEventType.NoticeUpdated) {
      return ids.has(noticeSessionIDOf(ev.payload))
    }
    return false
  }

  // ensureWebRow 缺网页行时先 followLocalSession 建/取只读跟随行（本机行传
  // local_session_id，电脑条目传 session_key + cwd），拿到后并入成员行集合并
  // 回调 onFollowed；仍拿不到返回空串。已有网页行原样返回。
  async function ensureWebRow(detail: SessionDetail, targetID: string): Promise<string> {
    if (targetID !== '') return targetID
    const agentID = detail.conversation?.agent_id ?? deps.followTarget().agentId
    if (agentID === '') {
      deps.toast(deps.t('chatConversation.noAgent'))
      return ''
    }
    const result = await followLocalSession(
      detail.source !== 'agent'
        ? { agent_id: agentID, local_session_id: detail.id }
        : { agent_id: agentID, session_key: detail.session_key ?? '', cwd: detail.cwd ?? '' },
    )
    const followed = result.follow_session_id
    if (followed === '') return ''
    // 跟随行建好即并入成员行集合：守卫拒绝与审批事件来自这个新行。
    if (!extraRowIDs.value.includes(followed)) {
      extraRowIDs.value = [...extraRowIDs.value, followed]
    }
    deps.onFollowed(followed)
    return followed
  }

  // sayUnified 新服务端（有 conversation 块）：两份签名都带（能带就带），
  // 服务器选路后只用对应一份；按回应 route 处理指令回调/详情重拉/续开等待。
  async function sayUnified(detail: SessionDetail, text: string): Promise<SayOutcome> {
    const conv = detail.conversation
    if (conv === null || conv === undefined) return { ok: false, route: '' }
    const pageID = deps.sessionID()
    // 本机行 ID 与 interject_auth 载荷同源（票 67 审查修复 4）：没有本机行
    // 就不签 interject_auth、请求体也不带 local_session_id。
    const localID = conv.local_session_id ?? detail.interject?.local_session_id ?? ''
    const convWebID = conv.web_session_id ?? ''
    // 只在确实需要网页行时才先 follow：没网页行且按 driver 形态会走网页
    // 路径（none，或 local_running 但没有本机行）。有本机行的指令路径（含
    // 子代理、接入码已撤销的本机行）直接发 say，不去 follow（follow 会 409）。
    const needsWebRow =
      convWebID === '' && (conv.driver.state === 'none' || (conv.driver.state === 'local_running' && localID === ''))
    const targetID = needsWebRow ? await ensureWebRow(detail, '') : convWebID
    if (needsWebRow && targetID === '') return { ok: false, route: '' }
    const model = modelForWire(detail.model ?? '')
    const effort = detail.effort ?? ''
    // 没有网页行（指令路径）就不带 send_auth；有网页行时两份签名都带。
    const sendAuth =
      targetID === ''
        ? undefined
        : await commandAuth(
            deps.signing(),
            SIGN_ACTION_SEND,
            sendPayload({ cwd: detail.cwd ?? '', session_row_id: targetID, text, model, effort }),
          )
    const interjectAuth =
      localID === ''
        ? undefined
        : await commandAuth(
            deps.signing(),
            SIGN_ACTION_INTERJECT,
            interjectPayload({ session_row_id: localID, text }),
          )
    const body: SayInput = {
      text,
      ...(model !== '' ? { model } : {}),
      ...(effort !== '' ? { effort } : {}),
      ...(localID !== '' ? { local_session_id: localID } : {}),
      ...(sendAuth !== undefined ? { send_auth: sendAuth } : {}),
      ...(interjectAuth !== undefined ? { interject_auth: interjectAuth } : {}),
    }
    const conversationID = conv.id !== '' ? conv.id : pageID
    const result = await sayConversation(conversationID, body)
    const route = result.route
    if (isInstructionRoute(route)) {
      const instruction = result.instruction ?? undefined
      if (instruction !== undefined) deps.onInstruction?.(instruction)
      // 指令路径成功但页面可能还停在旧详情（如本地刚出现新本机行）：静默重拉。
      void deps.refreshDetail?.()
      return instruction !== undefined ? { ok: true, route, instruction } : { ok: true, route }
    }
    if (route === 'web_resume' && targetID !== '') {
      // 远程助手起进程、服务器清 view_only：有界地重读详情，变成可写后写回页面。
      void waitForWritableDetail(targetID, () => active && deps.sessionID() === pageID, deps.applyDetail)
    }
    return { ok: true, route }
  }

  // sayLegacyInterject 旧服务端本机行可插话：走既有 sendInterjection（签名
  // 判定与请求都在共用函数里），指令并入气泡；route 仅按指令结果推导供面板
  // 撤掉乐观回显，不标路由。
  async function sayLegacyInterject(detail: SessionDetail, text: string): Promise<SayOutcome> {
    const local = detail.interject?.local_session_id ?? ''
    const agentID = deps.followTarget().agentId
    if (local === '' || agentID === '') return { ok: false, route: '' }
    try {
      const created = await sendInterjection({
        localSessionID: local,
        agentID,
        proxies: deps.proxies(),
        text,
      })
      deps.onInstruction?.(created)
      const route: SayRoute = created.status === 'delivered' && created.delivered_via === 'inbox' ? 'inbox' : 'queued'
      return { ok: true, route, instruction: created }
    } catch (err) {
      if (err instanceof InterjectBlockedError) {
        deps.toast(deps.t(err.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing'))
      } else {
        deps.toast(err instanceof ApiError ? err.message : deps.t('chatInterject.failed'))
      }
      return { ok: false, route: '' }
    }
  }

  // sayLegacy 旧服务端（conversation 为空）：按旧形态判定走旧 messages 接口
  // 或既有插话接口；结果无 route（不标路由）。
  async function sayLegacy(detail: SessionDetail, text: string): Promise<SayOutcome> {
    const mode = composerModeFor(detail)
    if (mode === 'interject') return sayLegacyInterject(detail, text)
    if (mode !== 'send' && mode !== 'continue_web') return { ok: false, route: '' }
    const pageID = deps.sessionID()
    let targetID = webRowIDOf(detail)
    if (mode === 'continue_web' && targetID === '') {
      targetID = await ensureWebRow(detail, '')
    }
    if (targetID === '') return { ok: false, route: '' }
    const model = modelForWire(detail.model ?? '')
    const effort = detail.effort ?? ''
    const auth = await commandAuth(
      deps.signing(),
      SIGN_ACTION_SEND,
      sendPayload({ cwd: detail.cwd ?? '', session_row_id: targetID, text, model, effort }),
    )
    if (model !== '' || effort !== '') {
      await sendSessionMessage(targetID, text, auth, model, effort)
    } else if (auth === undefined) {
      await sendSessionMessage(targetID, text)
    } else {
      await sendSessionMessage(targetID, text, auth)
    }
    if (mode === 'continue_web') {
      // 第一条消息让远程助手起进程、服务器清 view_only：有界地重读详情，
      // 变成可写后写回页面（输入框随之切到“直接发”）。
      void waitForWritableDetail(targetID, () => active && deps.sessionID() === pageID, deps.applyDetail)
    }
    return { ok: true, route: '' }
  }

  // say 统一发话：trim/空串/在途守卫；新服务端走统一端点，旧服务端走 legacy
  // 分支。失败 toast 服务端白话并返回 ok=false（草稿保留）。
  async function say(rawText: string): Promise<SayOutcome> {
    const text = rawText.trim()
    if (text === '' || sending.value) return { ok: false, route: '' }
    const detail = deps.detail()
    if (detail === null) return { ok: false, route: '' }
    sending.value = true
    try {
      if (detail.conversation === null || detail.conversation === undefined) {
        return await sayLegacy(detail, text)
      }
      return await sayUnified(detail, text)
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('sessions.chatSendFailed'))
      // 409 conflict（本机行/模型刚变）：页面详情还是旧值，静默重拉后再重试。
      if (err instanceof ApiError && err.status === 409 && err.code === 'conflict') {
        void deps.refreshDetail?.()
      }
      return { ok: false, route: '' }
    } finally {
      sending.value = false
    }
  }

  // submit 提交草稿：成功清空输入框，失败保留草稿可重试（toast 已给）。
  async function submit(): Promise<void> {
    const text = draft.value.trim()
    if (text === '' || sending.value) return
    const outcome =
      deps.sendWithEcho !== undefined
        ? await deps.sendWithEcho(text, say)
        : await say(text)
    if (outcome.ok) draft.value = ''
  }

  // stop 打断当前生成（进程保留，票 21 语义）：对着网页行发 interrupt。
  async function stop(): Promise<void> {
    const detail = deps.detail()
    if (detail === null) return
    const targetID = webRowIDOf(detail)
    if (targetID === '') return
    try {
      await interruptSession(targetID)
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('sessions.chatStopFailed'))
    }
  }

  return {
    composerMode,
    webSessionID,
    permSessionIDs,
    rowIDs,
    isCurrentRow,
    sending,
    draft,
    submit,
    stop,
    say,
  }
}
