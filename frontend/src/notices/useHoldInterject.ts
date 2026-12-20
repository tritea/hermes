// 收件箱 / 提醒详情 / 会话详情共用的留话组合式函数（票 70；审查修复
// 1、3）：挂载时查会话详情与远程助手列表，选出目标助手并给出说明键；
// 发送经共用发话函数 sendInterjection（签名 + 插话接口）。页面已有详情
// 时可传入，不再重复请求详情；加载失败会记下失败状态，点发送时先重拉
// 一次再决定能不能发；切换会话时旧请求不覆盖新结果。请求与文案在这里
// 收口，判定在 notices/holdInterjectModel（纯函数）。
import { computed, ref, watch } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import { ApiError } from '@/api/client'
import type { AgentProxy, SessionDetail } from '@/api/schema'
import { getClaudeSession, listAgentProxies } from '@/api/endpoints'
import { pickFollowAgent } from '@/components/chatViewModel'
import type { FollowTarget } from '@/components/chatViewModel'
import { InterjectBlockedError, sendInterjection } from '@/components/interjectSend'
import type { Translate } from '@/components/chatWorkspaceModel'
import { holdInterjectNoteKey } from '@/notices/holdInterjectModel'
import type { HoldInterjectNote, HoldInterjectStatus } from '@/notices/holdInterjectModel'

export interface HoldInterjectDeps {
  sessionID: () => string
  t: Translate
  toast: (message: string) => void
  // detail 可选：页面已经拿到带 interject 块的会话详情（会话详情页的
  // session）时传入，就不单独请求 GET /sessions/{id}。
  detail?: () => SessionDetail | null
}

export interface HoldInterject {
  // available 详情已加载且 interject.enabled：会话详情页据此决定出不出表单。
  available: ComputedRef<boolean>
  // localSessionID 本机行 ID（签名载荷与请求体都取它）；没有可插话的本机行
  // 时为空串。
  localSessionID: ComputedRef<string>
  noteKey: ComputedRef<HoldInterjectNote>
  disabled: ComputedRef<boolean>
  sending: Ref<boolean>
  // send 留一句话：成功返回 true（页面据此清空草稿与提示已发送）；失败
  // 自己 toast，返回 false（草稿保留）。加载失败时先重拉一次再决定。
  send: (text: string) => Promise<boolean>
}

export function useHoldInterject(deps: HoldInterjectDeps): HoldInterject {
  const internalDetail = ref<SessionDetail | null>(null)
  const proxies = ref<readonly AgentProxy[] | null>(null)
  const status = ref<HoldInterjectStatus>('loading')
  const sending = ref(false)

  const detail = computed<SessionDetail | null>(() =>
    deps.detail !== undefined ? deps.detail() : internalDetail.value,
  )

  const available = computed<boolean>(() => detail.value !== null && detail.value.interject?.enabled === true)

  const localSessionID = computed<string>(() => {
    const gate = detail.value?.interject
    if (gate === null || gate === undefined || gate.enabled !== true) return ''
    return gate.local_session_id ?? ''
  })

  const target = computed<FollowTarget>(() => pickFollowAgent(proxies.value ?? [], detail.value?.cwd ?? ''))

  const noteKey = computed<HoldInterjectNote>(() =>
    holdInterjectNoteKey({
      status: status.value,
      interject: detail.value?.interject ?? null,
      target: target.value,
    }),
  )

  // disabled 输入/提交端的禁用条件：加载中禁用；加载失败不禁用（点发送
  // 会先重拉一次，给出重试的机会）；其余要本机行可用、助手选得到且在线。
  const disabled = computed<boolean>(() => {
    if (status.value === 'loading') return true
    if (status.value === 'failed') return false
    return localSessionID.value === '' || target.value.state !== 'ready' || !target.value.online
  })

  // loadSeq 让切换会话后的旧请求作废：晚到的结果不能覆盖新会话的状态。
  let loadSeq = 0

  // load 查远程助手列表（没有传入已有详情时再查会话详情）：失败记
  // failed（不当作没装 hook）；成功才写入结果。
  async function load(): Promise<void> {
    const seq = ++loadSeq
    const id = deps.sessionID()
    if (id === '') {
      internalDetail.value = null
      proxies.value = null
      status.value = 'loading'
      return
    }
    status.value = 'loading'
    proxies.value = null
    if (deps.detail === undefined) internalDetail.value = null
    try {
      const [nextDetail, nextProxies] = await Promise.all([
        deps.detail !== undefined ? Promise.resolve(deps.detail()) : getClaudeSession(id),
        listAgentProxies(),
      ])
      if (seq !== loadSeq) return
      if (deps.detail === undefined) internalDetail.value = nextDetail
      proxies.value = nextProxies
      status.value = 'ready'
    } catch {
      if (seq !== loadSeq) return
      status.value = 'failed'
    }
  }

  async function send(rawText: string): Promise<boolean> {
    if (sending.value) return false
    const text = rawText.trim()
    if (text === '') return false
    // 上次加载失败：点发送先重拉一次，再按新状态决定能不能发。
    if (status.value === 'failed') await load()
    if (status.value !== 'ready' || disabled.value) {
      deps.toast(deps.t(noteKey.value === '' ? 'holdInterject.loadFailed' : noteKey.value))
      return false
    }
    const local = localSessionID.value
    const agentID = target.value.agentId
    if (local === '' || agentID === '') {
      deps.toast(deps.t(noteKey.value === '' ? 'holdInterject.loadFailed' : noteKey.value))
      return false
    }
    sending.value = true
    try {
      await sendInterjection({ localSessionID: local, agentID, proxies: proxies.value ?? [], text })
      // 卡片/提醒详情要重拉详情刷新挂起状态；页面传入已有详情时由页面
      // 自己刷新队列，这里不再多发详情请求。
      if (deps.detail === undefined) void load()
      return true
    } catch (err) {
      if (err instanceof InterjectBlockedError) {
        deps.toast(deps.t(err.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing'))
      } else if (err instanceof ApiError) {
        deps.toast(err.message)
      } else {
        deps.toast(deps.t('chatInterject.failed'))
      }
      return false
    } finally {
      sending.value = false
    }
  }

  watch(deps.sessionID, () => {
    void load()
  }, { immediate: true })

  return { available, localSessionID, noteKey, disabled, sending, send }
}