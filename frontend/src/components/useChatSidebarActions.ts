// 侧栏的行级动作与停止（从 ChatSidebar 拆出的职责；票 45/19/23 语义随迁，
// 票 55 只挪位置不改行为）：行级停止（失败必须 toast 服务端文案）、停止全
// 部远程对话（确认弹窗 + 按条数提示）、点行的动作面板（已知行且电脑上没
// 有同键副本直接进入；其余弹面板给“继续/接管/复制”）、接管与复制的签名
// 判定与续开请求。
import { ref } from 'vue'
import { showConfirmDialog } from 'vant'
import { ApiError } from '@/api/client'
import { followLocalSession } from '@/api/agentFollow'
import { interruptSession, resumeAgentSession, stopAllAgentSessions, stopSession } from '@/api/endpoints'
import type { AgentProxy } from '@/api/schema'
import { resumablePageCache } from '@/components/chatSidebarCache'
import type { SidebarRowView } from '@/components/chatSidebarModel'
import { pickFollowAgent } from '@/components/chatViewModel'
import { resumeTargetId } from '@/components/agentPanelModel'
import { modelForWire, resumePayload } from '@/security/commandPayload'
import { commandAuth, proxySigningStateOf } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'
import { SIGN_ACTION_RESUME } from '@/security/signing'
import type { Translate } from '@/components/chatWorkspaceModel'

export interface ChatSidebarActionsDeps {
  selectedProxy: () => AgentProxy | undefined
  t: Translate
  toast: (message: string) => void
  // openSession 进入一条对话（侧栏 emit('open') 的落点）。
  openSession: (id: string) => void
  // afterStopAll 停止全部成功后的收尾：清分页状态并静默重拉列表。
  afterStopAll: () => void
  // afterEnded 结束成功后的收尾（票 60）：乐观摘行与延迟强刷由侧栏编排
  // （置顶组与树的数据都归它管）。
  afterEnded: (rowId: string) => void
}

export function useChatSidebarActions(deps: ChatSidebarActionsDeps) {
  // stoppingIds 停止在途的行；stoppedIds 已成功停止、状态尚未回流的行
  // （评审：停止按钮在轮次信号到达前还在，用户再点不能发第二次中断）。
  const stoppingIds = ref<ReadonlySet<string>>(new Set())
  const stoppedIds = ref<ReadonlySet<string>>(new Set())
  const stoppingAll = ref(false)
  // endingIds 结束在途的行（票 60）：按钮禁用防重复。成功后不落“已结束”
  // 记忆——重复点击也只是把幂等的 stop 再发一次（行不在场按已结束收敛），
  // 行从置顶组消失靠状态事件回流，落定标记反而会卡住“重新打开”的行。
  const endingIds = ref<ReadonlySet<string>>(new Set())

  // —— 行级停止（票 45 ⑥）：失败必须 toast 服务端文案 ——

  async function stopRow(row: SidebarRowView): Promise<void> {
    if (stoppingIds.value.has(row.id) || stoppedIds.value.has(row.id)) return
    stoppingIds.value = new Set([...stoppingIds.value, row.id])
    try {
      await interruptSession(row.id)
      // 成功即落定：行还显示运行中（状态尚未回流）时再点也不过是重复
      // 打断；等状态变化（watch sessions）再解除。
      stoppedIds.value = new Set([...stoppedIds.value, row.id])
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('sessions.chatStopFailed'))
    } finally {
      stoppingIds.value = new Set([...stoppingIds.value].filter((id) => id !== row.id))
    }
  }

  // —— 行级结束（票 60）：进程退出，行收敛“已结束”并释放并发名额 ——

  async function endRow(row: SidebarRowView): Promise<void> {
    if (endingIds.value.has(row.id)) return
    endingIds.value = new Set([...endingIds.value, row.id])
    try {
      await stopSession(row.id)
      // 成功即收尾（票 60）：轮次信号不覆盖 session_ended/状态变化，行不
      // 会自己从置顶组消失——乐观摘行与延迟强刷交给 afterEnded。
      deps.afterEnded(row.id)
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('chatEnd.endFailed'))
    } finally {
      endingIds.value = new Set([...endingIds.value].filter((id) => id !== row.id))
    }
  }

  // —— 停止全部（票 23 语义随迁，票 55 起收进“⋯”菜单）——

  async function stopAll(): Promise<void> {
    if (stoppingAll.value) return
    try {
      await showConfirmDialog({
        title: deps.t('agentPanel.stopAllTitle'),
        message: deps.t('agentPanel.stopAllWarn'),
        confirmButtonText: deps.t('agentPanel.stopAllConfirm'),
        cancelButtonText: deps.t('common.cancel'),
      })
    } catch {
      return // 用户取消
    }
    stoppingAll.value = true
    try {
      const res = await stopAllAgentSessions()
      deps.toast(deps.t('agentPanel.stopAllDone', { n: res.stopped }))
      resumablePageCache.clear()
      deps.afterStopAll()
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('common.loadFailed'))
    } finally {
      stoppingAll.value = false
    }
  }

  // —— 动作面板（票 45 ⑤）——

  // openRow 点一条对话（评审）：已知行且电脑上没有同键副本 → 唯一动作就是
  // 继续，直接进入对话；只在电脑上、或已知但电脑上还有一份 → 弹底部动作
  // 面板，让用户选。
  const actionRow = ref<SidebarRowView | null>(null)
  const actionFolder = ref('')
  const actionBusy = ref(false)

  function openRow(row: SidebarRowView, folderPath: string): void {
    if (row.kind === 'known' && !row.onComputer) {
      deps.openSession(row.id)
      return
    }
    actionRow.value = row
    actionFolder.value = folderPath
  }

  function closeAction(): void {
    actionRow.value = null
    actionBusy.value = false
  }

  // signingCheck 续开/接管前的签名判定：要求签名而未配对时提示去配对（与
  // 既有续开按钮同一口径），返回 null 表示不放行。
  async function signingCheck(): Promise<ProxySigningState | null> {
    const signing = await proxySigningStateOf(deps.selectedProxy())
    if (signing.blocked) {
      deps.toast(deps.t(signing.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing'))
      return null
    }
    return signing
  }

  // resumeRow 接管或复制一份（票 19 方案 C / 票 45）：接管先确认并发写风险，
  // 两者都按当前助手签名；成功后导航到目标会话行。失败 toast 服务端消息。
  async function resumeRow(row: SidebarRowView, mode: 'fork' | 'takeover'): Promise<void> {
    const item = row.resumable
    const proxy = deps.selectedProxy()
    if (item === null || proxy === undefined || actionBusy.value) return
    if (mode === 'takeover') {
      try {
        await showConfirmDialog({
          title: deps.t('agentPanel.takeoverTitle'),
          message: deps.t('agentPanel.takeoverWarn'),
          confirmButtonText: deps.t('agentPanel.takeoverConfirm'),
          cancelButtonText: deps.t('common.cancel'),
        })
      } catch {
        return // 用户取消：什么都不发
      }
    }
    const signing = await signingCheck()
    if (signing === null) return
    const folder = item.folder !== undefined && item.folder !== '' ? item.folder : actionFolder.value
    const agentId = proxy.agent_id
    // 票 58：既有 Hermes 行带 model/effort 时，续开请求体与签名载荷都要
    // 带上（服务端按请求原样下发，不补值）；仅电脑行没有行取值 → 不带键。
    const model = modelForWire(row.known?.model ?? '')
    const effort = row.known?.effort ?? ''
    const choiceBody = {
      ...(model !== '' ? { model } : {}),
      ...(effort !== '' ? { effort } : {}),
    }
    actionBusy.value = true
    try {
      const auth = await commandAuth(
        signing,
        SIGN_ACTION_RESUME,
        resumePayload({ cwd: folder, fork: mode === 'fork', session_id: item.session_id, model, effort }),
      )
      const created =
        mode === 'fork'
          ? await resumeAgentSession({
              agent_id: agentId,
              session_id: item.session_id,
              fork: true,
              folder,
              ...choiceBody,
              auth,
            })
          : await resumeAgentSession({
              agent_id: agentId,
              session_id: item.session_id,
              folder,
              mode: 'takeover',
              ...choiceBody,
              auth,
            })
      closeAction()
      deps.openSession(resumeTargetId(created.claude_session_id, item.session_id))
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('agentPanel.resumeFailed'))
    } finally {
      actionBusy.value = false
    }
  }

  // continueRow 继续对话：只对已知行成立（Hermes 行就是这条对话本身，按行
  // ID 进入）。电脑条目没有行 ID（票 47），面板不会出现这个按钮，这里再
  // 守一道。
  function continueRow(): void {
    const row = actionRow.value
    if (row === null || row.known === null) return
    closeAction()
    deps.openSession(row.id)
  }

  function takeoverRow(): void {
    if (actionRow.value !== null) void resumeRow(actionRow.value, 'takeover')
  }

  function forkRow(): void {
    if (actionRow.value !== null) void resumeRow(actionRow.value, 'fork')
  }

  // viewRow 看进展（票 65）：电脑条目按会话键 + 目录请远程助手只读跟随，
  // 不起进程、不要签名；成功后收起面板并进入跟随行工作台（离线也进入，
  // 页面给离线提示），失败 toast 服务端消息。
  async function viewRow(): Promise<void> {
    const row = actionRow.value
    const item = row?.resumable ?? null
    const proxy = deps.selectedProxy()
    if (row === null || row.kind !== 'computer' || item === null || proxy === undefined || actionBusy.value) return
    const folder = item.folder !== undefined && item.folder !== '' ? item.folder : actionFolder.value
    const target = pickFollowAgent([proxy], folder)
    if (target.state !== 'ready' || target.agentId === '') return
    actionBusy.value = true
    try {
      const result = await followLocalSession({
        agent_id: target.agentId,
        session_key: item.session_id,
        cwd: folder,
      })
      closeAction()
      deps.openSession(result.follow_session_id)
    } catch (err) {
      deps.toast(err instanceof ApiError ? err.message : deps.t('chatView.failed'))
    } finally {
      actionBusy.value = false
    }
  }

  return {
    stoppingIds,
    stoppedIds,
    stoppingAll,
    endingIds,
    actionRow,
    actionFolder,
    actionBusy,
    stopRow,
    endRow,
    stopAll,
    openRow,
    closeAction,
    continueRow,
    takeoverRow,
    forkRow,
    viewRow,
  }
}
