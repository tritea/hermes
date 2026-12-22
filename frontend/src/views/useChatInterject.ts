// 插话的 IO 编排（票 67，规划 §2 C9；票 73 统一输入后只留气泡与状态机）：
// 气泡列表（本机行上的全部指令）、合并统一发话回应里的指令（mergeInstruction）、
// 撤销、结束等待、instruction.updated 原地替换与挂起提醒触发的详情静默重拉。
// 请求与事件载荷在这里收口；判定在 chatInterjectModel（纯函数，直连单测）。
// 工作台挂载时调用本组合式函数（setup 上下文）。
import { computed, ref, watch } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import { ApiError } from '@/api/client'
import { cancelInstruction, endNoticeHold, listInstructions } from '@/api/endpoints'
import { instructionSchema } from '@/api/schema'
import type { Instruction } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import { interjectionItemsOf } from '@/components/chatInterjectModel'
import type { InterjectionItem } from '@/components/chatInterjectModel'
import type { Translate } from '@/components/chatWorkspaceModel'

export interface ChatInterjectDeps {
  detail: () => import('@/api/schema').SessionDetail | null
  t: Translate
  toast: (message: string) => void
  refreshDetail: () => Promise<void> | void
}

export interface ChatInterject {
  items: Ref<InterjectionItem[]>
  ending: Ref<boolean>
  localSessionID: ComputedRef<string>
  // mergeInstruction 把统一发话回应里的指令（或 instruction.updated）并入
  // 气泡列表：认识的 id 原地替换，新 id 追加（全程新数组，不可变约定）。
  mergeInstruction: (instruction: Instruction) => void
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
  const ending = ref(false)

  // localSessionID 本机行 ID（指令挂在这里，见规划 §0 第 2 条）：详情的
  // interject 块给出；enabled=false 或块为 null 时为空——没有本机行就没有
  // 指令列表可拉。
  const localSessionID = computed(() => {
    const gate = deps.detail()?.interject
    if (gate === null || gate === undefined || gate.enabled !== true) return ''
    return gate.local_session_id ?? ''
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

  // mergeItem 把一条指令并进气泡列表：认识的 id 原地替换，新 id 追加
  // （全程新数组，不可变约定）。
  function mergeItem(created: Instruction): void {
    const next = interjectionItemsOf([created])[0]
    if (next === undefined) return
    items.value = items.value.some((it) => it.id === next.id)
      ? items.value.map((it) => (it.id === next.id ? next : it))
      : [...items.value, next]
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
  // 的 interject.hold_notice_id；成功后静默重拉详情（输入框上方临时行的
  // 倒计时随 hold_until 消失）。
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
    items, ending, localSessionID,
    mergeInstruction: mergeItem, revoke, endHold, onStreamEvent, touchesNotice: noticeTouchesLocal,
  }
}
