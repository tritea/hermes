// 票 68：对话页输入框形态与发送编排（规划 §3 C3.1、§1 第 4 条）——由会话
// 详情里的 conversation 块算出输入框形态、要发消息的网页行 ID 与成员行
// 集合；sendOrContinue 处理“直接发”与“在网页上继续”（没有网页行时先
// POST /agent/sessions/follow 建只读跟随行，再往新建的网页行发消息）；
// isCurrentRow 按成员行集合匹配事件。判定纯函数在 conversationModel；
// 签名载荷经 commandPayload（票 58）构造。
import { computed, onScopeDispose, ref, watch } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import { ApiError } from '@/api/client'
import { followLocalSession } from '@/api/agentFollow'
import { interruptSession, sendSessionMessage } from '@/api/endpoints'
import { requestSummarySchema, StreamEventType } from '@/api/schema'
import type { AgentProxy, SessionDetail, StreamEvent } from '@/api/schema'
import { rejectionOf } from '@/components/agentRejections'
import { composerModeOf } from '@/components/conversationModel'
import type { ComposerMode } from '@/components/conversationModel'
import type { FollowTarget } from '@/components/chatViewModel'
import type { Translate } from '@/components/chatWorkspaceModel'
import { modelForWire, sendPayload } from '@/security/commandPayload'
import { commandAuth } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'
import { SIGN_ACTION_SEND } from '@/security/signing'
import { waitForWritableDetail } from '@/views/useChatViewFollow'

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
  // sendWithEcho 工作台的发送通道：把回显与异步拒绝/重发交给面板处理
  // （缺省直接走 sendOrContinue，不做回显）。
  sendWithEcho?: (text: string, send: (text: string) => Promise<boolean>) => Promise<boolean>
}

export interface ChatComposerMode {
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
  sendOrContinue: (text: string) => Promise<boolean>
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

  // sendOrContinue 发送一条消息（send 直接发；continue_web 没有网页行时先
  // followLocalSession 建只读跟随行，再往新网页行发）。成功返回 true；
  // 空正文/形态不对/失败返回 false（失败已 toast 服务端白话）。
  async function sendOrContinue(rawText: string): Promise<boolean> {
    const text = rawText.trim()
    if (text === '' || sending.value) return false
    const detail = deps.detail()
    if (detail === null) return false
    const mode = composerModeFor(detail)
    if (mode !== 'send' && mode !== 'continue_web') return false
    const pageID = deps.sessionID()
    sending.value = true
    try {
      let targetID = webRowIDOf(detail)
      if (mode === 'continue_web' && targetID === '') {
        const agentID = detail.conversation?.agent_id ?? deps.followTarget().agentId
        if (agentID === '') {
          deps.toast(deps.t('chatConversation.noAgent'))
          return false
        }
        const result = await followLocalSession(
          detail.source !== 'agent'
            ? { agent_id: agentID, local_session_id: detail.id }
            : { agent_id: agentID, session_key: detail.session_key ?? '', cwd: detail.cwd ?? '' },
        )
        targetID = result.follow_session_id
        if (targetID === '') return false
        // 跟随行建好即并入成员行集合：守卫拒绝与审批事件来自这个新行。
        if (!extraRowIDs.value.includes(targetID)) {
          extraRowIDs.value = [...extraRowIDs.value, targetID]
        }
        deps.onFollowed(targetID)
      }
      if (targetID === '') return false
      const model = modelForWire(detail.model ?? '')
      const effort = detail.effort ?? ''
      const auth = await commandAuth(
        deps.signing(),
        SIGN_ACTION_SEND,
        sendPayload({
          cwd: detail.cwd ?? '',
          session_row_id: targetID,
          text,
          model,
          effort,
        }),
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
      return true
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('sessions.chatSendFailed'))
      return false
    } finally {
      sending.value = false
    }
  }

  // submit 提交草稿：成功清空输入框，失败保留草稿可重试（toast 已给）。
  async function submit(): Promise<void> {
    const text = draft.value.trim()
    if (text === '' || sending.value) return
    const ok =
      deps.sendWithEcho !== undefined
        ? await deps.sendWithEcho(text, sendOrContinue)
        : await sendOrContinue(text)
    if (ok) draft.value = ''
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
    sendOrContinue,
  }
}