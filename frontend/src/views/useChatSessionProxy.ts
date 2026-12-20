// 对话页所属远程助手快照、签名判定与派生的会话状态（从 ChatWorkspaceView
// 拆出，控制行数；票 68）：conversation 块的 agent_id 优先，旧服务端缺块
// 回退 token_name；agent 离线/暂停/驱动状态供 composer 与动作区使用。
import { computed, ref } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import { listAgentProxies } from '@/api/endpoints'
import type { AgentProxy, SessionDetail } from '@/api/schema'
import type { ConversationDriver } from '@/api/conversationSchema'
import { findProxyByTokenName, proxySigningStateOf, UNSIGNED_STATE } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'

export interface ChatSessionProxyDeps {
  detail: () => SessionDetail | null
}

export interface ChatSessionProxy {
  proxies: Ref<AgentProxy[] | null>
  loadProxies: () => Promise<void>
  signingState: Ref<ProxySigningState>
  refreshSigningState: () => Promise<void>
  sessionProxy: ComputedRef<AgentProxy | undefined>
  sessionPaused: ComputedRef<boolean>
  agentOffline: ComputedRef<boolean>
  driverState: ComputedRef<ConversationDriver>
  driverAgentOnline: ComputedRef<boolean>
}

// proxyForDetail 当前对话所属远程助手：详情 conversation 块的 agent_id
// 优先（票 68 §2.3）；旧服务端缺块回退 token 名。
function proxyForDetail(list: AgentProxy[], detail: SessionDetail | null): AgentProxy | undefined {
  const agentID = detail?.conversation?.agent_id ?? ''
  if (agentID !== '') return list.find((item) => item.agent_id === agentID)
  return findProxyByTokenName(list, detail?.token_name)
}

export function useChatSessionProxy(deps: ChatSessionProxyDeps): ChatSessionProxy {
  const proxies = ref<AgentProxy[] | null>(null)
  const signingState = ref<ProxySigningState>(UNSIGNED_STATE)

  async function loadProxies(): Promise<void> {
    try {
      proxies.value = await listAgentProxies()
    } catch {
      proxies.value = null
    }
  }

  async function refreshSigningState(): Promise<void> {
    const detail = deps.detail()
    if (detail === null) {
      signingState.value = UNSIGNED_STATE
      return
    }
    const proxy = proxyForDetail(proxies.value ?? [], detail)
    const state = await proxySigningStateOf(proxy)
    // 迟到的判定不覆盖已切到别的对话的快照。
    if (deps.detail() === detail) signingState.value = state
  }

  const sessionProxy = computed(() => proxyForDetail(proxies.value ?? [], deps.detail()))

  // sessionPaused 当前会话所在远程助手是否在本机暂停（票 27）。
  const sessionPaused = computed(() => sessionProxy.value?.paused === true)

  // agentOffline 当前对话所属远程助手是否离线（票 68：看 conversation 块的
  // agent_online；旧服务端缺块回退代理面板快照）。
  const agentOffline = computed(() => {
    const detail = deps.detail()
    if (detail === null) return false
    const conv = detail.conversation
    if (conv !== null && conv !== undefined) return conv.driver.agent_online !== true
    return sessionProxy.value?.online !== true
  })

  const driverState = computed<ConversationDriver>(() => deps.detail()?.conversation?.driver.state ?? 'none')
  const driverAgentOnline = computed(() => {
    const detail = deps.detail()
    if (detail === null) return false
    const conv = detail.conversation
    if (conv !== null && conv !== undefined) return conv.driver.agent_online === true
    return sessionProxy.value?.online === true
  })

  return {
    proxies,
    loadProxies,
    signingState,
    refreshSigningState,
    sessionProxy,
    sessionPaused,
    agentOffline,
    driverState,
    driverAgentOnline,
  }
}