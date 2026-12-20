// 侧栏的行级动作与停止（从 ChatSidebar 拆出的职责；票 45/19/23 语义随迁，
// 票 68 统一对话后去掉底部动作面板与接管/复制动作）：点已知对话直接进入；
// 点只在电脑上的条目按会话键 + 目录建只读跟随行再进入（票 65 的“看进展”
// 逻辑）；行级停止（失败必须 toast 服务端文案）、停止全部远程对话（确认
// 弹窗 + 按条数提示）。
import { ref } from 'vue'
import { showConfirmDialog } from 'vant'
import { ApiError } from '@/api/client'
import { followLocalSession } from '@/api/agentFollow'
import { interruptSession, stopAllAgentSessions, stopSession } from '@/api/endpoints'
import type { AgentProxy } from '@/api/schema'
import { resumablePageCache } from '@/components/chatSidebarCache'
import type { SidebarRowView } from '@/components/chatSidebarModel'
import { pickFollowAgent } from '@/components/chatViewModel'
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
  // actionBusy 建跟随行在途（防重复点击）。
  const actionBusy = ref(false)

  // —— 行级停止（票 45 ⑥）：失败必须 toast 服务端文案 ——

  async function stopRow(row: SidebarRowView): Promise<void> {
    if (stoppingIds.value.has(row.id) || stoppedIds.value.has(row.id)) return
    stoppingIds.value = new Set([...stoppingIds.value, row.id])
    try {
      await interruptSession(row.id)
      // 成功即落定：行还显示运行中（状态尚未回流）时再点也不过是重复
      // 打断；等状态变化（watch conversations）再解除。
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

  // —— 打开一行（票 68）：已知对话直接进入；只在电脑上的条目建只读跟随
  // 行再进入（规划 §1 第 6 条）。——

  async function openRow(row: SidebarRowView, folderPath = ''): Promise<void> {
    if (row.kind === 'known') {
      deps.openSession(row.id)
      return
    }
    await viewRow(row, folderPath)
  }

  // viewRow 电脑条目按会话键 + 目录请远程助手只读跟随（不起进程、不要签
  // 名）；成功后进入跟随行（离线也进入，页面给离线提示），失败 toast 服
  // 务端消息。
  async function viewRow(row: SidebarRowView, folderPath = ''): Promise<void> {
    const item = row.resumable
    const proxy = deps.selectedProxy()
    if (row.kind !== 'computer' || item === null || actionBusy.value) return
    const folder = item.folder !== undefined && item.folder !== '' ? item.folder : folderPath
    const target = pickFollowAgent(proxy === undefined ? [] : [proxy], folder)
    if (target.state !== 'ready' || target.agentId === '') return
    actionBusy.value = true
    try {
      const result = await followLocalSession({
        agent_id: target.agentId,
        session_key: item.session_id,
        cwd: folder,
      })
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
    actionBusy,
    stopRow,
    endRow,
    stopAll,
    openRow,
    viewRow,
  }
}