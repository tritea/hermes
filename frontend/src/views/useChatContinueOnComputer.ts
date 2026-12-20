// 票 68：对话页输入框下方的两个动作（规划 §3 C3.2、§1 第 4/6 条）——
// “在电脑上继续”只在网页上在跑时出现：确认后结束网页这边的进程（Hermes
// 不能替用户在电脑上开窗口），并提示在电脑上重新打开这条对话；“复制一份
// 继续”对所有非子代理、有会话键的对话可用，按 mode=fork 续开新对话并跳转。
// 签名判定与续开请求沿用既有口径（票 19/24/58/70）。
import { computed, ref } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import { showConfirmDialog } from 'vant'
import { ApiError } from '@/api/client'
import { resumeAgentSession, stopSession } from '@/api/endpoints'
import type { AgentProxy, SessionDetail } from '@/api/schema'
import { pickForkAgent, type Translate } from '@/components/chatWorkspaceModel'
import { resumeTargetId } from '@/components/agentPanelModel'
import { modelForWire, resumePayload } from '@/security/commandPayload'
import { commandAuth, proxySigningStateOf } from '@/security/sessionSigning'
import { SIGN_ACTION_RESUME } from '@/security/signing'

export interface ChatContinueDeps {
  detail: () => SessionDetail | null
  sessionID: () => string
  proxies: () => readonly AgentProxy[] | null
  t: Translate
  toast: (message: string) => void
  router: { push: (path: string) => unknown }
}

export interface ChatContinue {
  busy: Ref<boolean>
  canFork: ComputedRef<boolean>
  continueOnComputer: () => Promise<void>
  forkOnComputer: () => Promise<void>
}

// forkAgentOf 选出“复制一份继续”的目标远程助手：会话详情 conversation 块
// 给了归属助手（agent_id）时以它为准（在线才可续开）；旧服务端/缺块回退
// 按目录子树挑在线助手（pickForkAgent）。子代理行与无会话键的对话不可续开。
export function forkAgentOf(
  detail: SessionDetail | null,
  proxies: readonly AgentProxy[] | null,
): AgentProxy | undefined {
  if (detail === null || detail.sub_agent === true) return undefined
  if ((detail.session_key ?? '') === '') return undefined
  const list = proxies ?? []
  const convAgent = detail.conversation?.agent_id ?? ''
  if (convAgent !== '') {
    return list.find((proxy) => proxy.agent_id === convAgent && proxy.online === true)
  }
  const target = pickForkAgent(list, detail.cwd ?? '')
  if (target.state !== 'ready') return undefined
  return list.find((proxy) => proxy.agent_id === target.agentId)
}

// webRowIDOf 在电脑上继续要结束的网页行：优先 conversation.web_session_id；
// 旧服务端缺块时远程来源的页面行回退自身行 ID。
function webRowIDOf(detail: SessionDetail): string {
  const convID = detail.conversation?.web_session_id ?? ''
  if (convID !== '') return convID
  return detail.source === 'agent' ? detail.id : ''
}

export function useChatContinueOnComputer(deps: ChatContinueDeps): ChatContinue {
  const busy = ref(false)

  const canFork = computed(() => forkAgentOf(deps.detail(), deps.proxies()) !== undefined)

  async function continueOnComputer(): Promise<void> {
    if (busy.value) return
    const detail = deps.detail()
    if (detail === null) return
    const webID = webRowIDOf(detail)
    if (webID === '') return
    try {
      await showConfirmDialog({
        title: deps.t('chatConversation.continueOnComputer'),
        message: deps.t('chatConversation.continueOnComputerWarn'),
        confirmButtonText: deps.t('chatConversation.continueOnComputer'),
        cancelButtonText: deps.t('common.cancel'),
      })
    } catch {
      return // 用户取消：弹窗 reject，什么都不做
    }
    busy.value = true
    try {
      await stopSession(webID)
      deps.toast(deps.t('chatConversation.continueOnComputerDone'))
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('chatEnd.endFailed'))
    } finally {
      busy.value = false
    }
  }

  async function forkOnComputer(): Promise<void> {
    if (busy.value) return
    const detail = deps.detail()
    if (detail === null) return
    const proxy = forkAgentOf(detail, deps.proxies())
    if (proxy === undefined) return
    const signing = await proxySigningStateOf(proxy)
    if (signing.blocked) {
      deps.toast(deps.t(signing.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing'))
      return
    }
    busy.value = true
    try {
      const folder = detail.cwd ?? ''
      const sessionKey = detail.session_key ?? ''
      // 票 58：既有行带 model/effort 时，续开请求体与签名载荷都要带上。
      const model = modelForWire(detail.model ?? '')
      const effort = detail.effort ?? ''
      const auth = await commandAuth(
        signing,
        SIGN_ACTION_RESUME,
        resumePayload({ cwd: folder, fork: true, session_id: sessionKey, model, effort }),
      )
      const created = await resumeAgentSession({
        agent_id: proxy.agent_id,
        session_id: sessionKey,
        mode: 'fork',
        folder,
        ...(model !== '' ? { model } : {}),
        ...(effort !== '' ? { effort } : {}),
        auth,
      })
      deps.router.push(`/chat/${resumeTargetId(created.claude_session_id, deps.sessionID())}`)
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('agentPanel.resumeFailed'))
    } finally {
      busy.value = false
    }
  }

  return { busy, canFork, continueOnComputer, forkOnComputer }
}