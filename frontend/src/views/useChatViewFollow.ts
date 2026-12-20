// 看完工作台（票 65）的“看进展”编排：本机对话页按本机行 ID 请远程助手
// 只读跟随；只读跟随行页按会话键 + 目录幂等重发（可在助手恢复后补一次）。
// followSessionID 初值取详情里的 follow_session_id（之前看过进展的本机行
// 挂载即从跟随行拉消息）；following 是请求在途标记；view() 成功记下跟随行
// ID，失败 toast 服务端消息（普通错误用 chatView.failed）。
import { computed, ref, watch } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import { ApiError } from '@/api/client'
import { followLocalSession } from '@/api/agentFollow'
import { getClaudeSession } from '@/api/endpoints'
import type { AgentProxy, SessionDetail } from '@/api/schema'
import { pickFollowAgent } from '@/components/chatViewModel'
import type { FollowTarget } from '@/components/chatViewModel'
import type { Translate } from '@/components/chatWorkspaceModel'

// 接管成功后服务器要等代理第一次上报非 ended 状态才清 view_only：有界地
// 重读详情，直到变成可写（或约 15 秒到点保持现状，不报错）。
export const TAKEOVER_POLL_INTERVAL_MS = 500
export const TAKEOVER_POLL_ATTEMPTS = 30

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

export async function waitForWritableDetail(
  targetID: string,
  isCurrent: () => boolean,
  apply: (detail: SessionDetail) => void,
): Promise<void> {
  for (let attempt = 0; attempt < TAKEOVER_POLL_ATTEMPTS; attempt += 1) {
    if (attempt > 0) await sleep(TAKEOVER_POLL_INTERVAL_MS)
    let detail: SessionDetail
    try {
      detail = await getClaudeSession(targetID)
    } catch {
      if (!isCurrent()) return
      continue
    }
    if (!isCurrent()) return
    if (detail.view_only !== true) {
      apply(detail)
      return
    }
  }
}

export interface ChatViewFollowDeps {
  detail: () => SessionDetail | null
  proxies: () => readonly AgentProxy[]
  t: Translate
  toast: (message: string) => void
}

export interface ChatViewFollow {
  followSessionID: Ref<string>
  following: Ref<boolean>
  followTarget: ComputedRef<FollowTarget>
  view: () => Promise<void>
}

const NO_FOLLOW_TARGET: FollowTarget = { state: 'offline', agentId: '', online: false }

export function useChatViewFollow(deps: ChatViewFollowDeps): ChatViewFollow {
  const followSessionID = ref('')
  const following = ref(false)

  // 详情到达或切换会话时同步跟随行 ID（服务器是权威来源：本机行带
  // follow_session_id，只读跟随行不带）。
  watch(
    () => deps.detail()?.follow_session_id ?? '',
    (id) => {
      followSessionID.value = id
    },
    { immediate: true },
  )

  const followTarget = computed<FollowTarget>(() => {
    const detail = deps.detail()
    if (detail === null) return NO_FOLLOW_TARGET
    return pickFollowAgent(deps.proxies(), detail.cwd ?? '')
  })

  // view 发起看进展：本机对话行按行 ID 定位（服务器取它的会话键与目录）；
  // 只读跟随行（电脑条目建的）按会话键 + 目录定位。目标不可用或请求在途
  // 时不发请求；离线仍发（服务器照建行、回 online:false）。
  async function view(): Promise<void> {
    if (following.value) return
    const detail = deps.detail()
    const target = followTarget.value
    if (detail === null || target.state !== 'ready' || target.agentId === '') return
    following.value = true
    try {
      const result = await followLocalSession(
        detail.source !== 'agent'
          ? { agent_id: target.agentId, local_session_id: detail.id }
          : { agent_id: target.agentId, session_key: detail.session_key ?? '', cwd: detail.cwd ?? '' },
      )
      followSessionID.value = result.follow_session_id
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('chatView.failed'))
    } finally {
      following.value = false
    }
  }

  return { followSessionID, following, followTarget, view }
}