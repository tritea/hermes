// 置顶组“打开着的对话”的数据装配（票 60，spec 决策 67）：这台电脑（选
// 中助手）上还占着进程的远程对话（running/waiting/idle，GLOSSARY：空闲
// 的也占并发名额）用现有 `GET /sessions?state=` 各取一次（limit 100），按
// token_name 对照助手名过滤（与树的已知行同一把尺子，assistantSessions），
// 行序在 chatSidebarModel.openConversationRows 里排好。切换助手与轮次信号
// （refreshToken）变化时重取；三份请求合一份短时小缓存（与
// resumablePageCache 同款做法，协议不动）——路由来回重挂侧栏不重拉。
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { ComputedRef } from 'vue'
import { listClaudeSessions } from '@/api/endpoints'
import type { SessionSummary } from '@/api/schema'
import { createMemoryCache } from '@/utils/memoryCache'
import {
  assistantSessions,
  openConversationRows,
  sessionsForTab,
  type SidebarRowView,
} from '@/components/chatSidebarModel'
import type { Translate } from '@/components/chatWorkspaceModel'

// OPEN_STATES 打开着的对话的三种状态；OPEN_PAGE_LIMIT 服务端单页上限（票
// 60 的现状：/sessions?state= 只收单值，limit 最大 100）。
const OPEN_STATES = ['running', 'waiting', 'idle'] as const
const OPEN_PAGE_LIMIT = 100

// openGroupCache：助手名 → 该助手打开着的对话快照。模块级——路由来回会
// 重挂侧栏，实例内的缓存活不过一次导航；60 秒 TTL 与条数上限用默认值。
const openGroupCache = createMemoryCache<string, SessionSummary[]>()

// resetOpenGroupCache 清空置顶组的快照缓存：手动刷新可调（与
// resetChatSidebarCache 同一角色），测试也用它隔离用例。
export function resetOpenGroupCache(): void {
  openGroupCache.clear()
}

export interface ChatOpenGroupDeps {
  // agentName 选中助手的展示名（会话按 token_name 对照）。
  agentName: () => string
  // enabled 置顶组只在聊天页签的第二层取数。
  enabled: () => boolean
  // refreshToken 父层的轮次信号计数：变化时跳过缓存重取（状态保真）。
  refreshToken: () => number
  t: Translate
}

export interface ChatOpenGroup {
  // rows 置顶组的行视图（活跃在前、空闲在后），空数组 = 整组不渲染。
  rows: ComputedRef<SidebarRowView[]>
  // hideUntilRefresh 结束成功后的乐观收尾（票 60）：清缓存、本地摘行，延
  // 迟 delayMs 后强刷一次（给进程退出与代理上报留时间）。
  hideUntilRefresh: (rowId: string, delayMs: number) => void
  // reload 绕过缓存强刷一次（手动刷新用）。
  reload: () => Promise<void>
}

export function useChatOpenGroup(deps: ChatOpenGroupDeps): ChatOpenGroup {
  // open 最近一次快照（三份状态查询合并、去重后的全集）。取数失败保留
  // 旧快照——置顶组是辅助视图，树里的已知行仍可用（与
  // reloadSessionsQuiet 同一取舍，不闪空、不弹错）。
  const open = ref<SessionSummary[]>([])
  // hiddenIds 结束成功后的乐观摘行标记（票 60）：点“结束”到状态事件/强
  // 刷回流之间有个窗口，快照还是旧的，行会多留一会儿——本地先摘掉。标
  // 记只活到下一次成功取数返回：那时以服务端为准（对话若被新消息重新打
  // 开，它会回来）。取数失败不清标记——结束已成功（204），旧行不该闪回。
  const hiddenIds = ref<ReadonlySet<string>>(new Set())

  // hide 把一条行标记成本地已摘（不可变替换）。
  function hide(rowId: string): void {
    hiddenIds.value = new Set([...hiddenIds.value, rowId])
  }

  // refreshTimer 结束后的延迟强刷（卸载即清，不在组件死后回写状态）。
  let refreshTimer: number | undefined

  onBeforeUnmount(() => {
    if (refreshTimer !== undefined) window.clearTimeout(refreshTimer)
  })

  // hideUntilRefresh 结束成功的乐观收尾（票 60）：清组缓存 + 摘行 + 延迟
  // delayMs 后强刷一次——立即强刷多半还是旧数据（进程退出、代理上报、服
  // 务器收敛都要时间）；强刷成功返回后标记解除，以服务端为准，被新消息重
  // 新打开的行会回来。
  function hideUntilRefresh(rowId: string, delayMs: number): void {
    openGroupCache.clear()
    hide(rowId)
    if (refreshTimer !== undefined) window.clearTimeout(refreshTimer)
    refreshTimer = window.setTimeout(() => {
      refreshTimer = undefined
      void load(true)
    }, delayMs)
  }

  // load 取一次快照：force=false 先查缓存；force=true（轮次信号）绕过
  // 缓存直取。助手切换在途的回应按助手名拦下，不落旧助手的数。成功落定
  // （缓存命中或取回）后清乐观标记——服务端数据已就位。
  async function load(force: boolean): Promise<void> {
    const name = deps.agentName()
    if (!deps.enabled() || name === '') return
    if (!force) {
      const cached = openGroupCache.get(name)
      if (cached !== undefined) {
        open.value = cached
        hiddenIds.value = new Set()
        return
      }
    }
    try {
      const pages = await Promise.all(OPEN_STATES.map((state) => listClaudeSessions({ state, limit: OPEN_PAGE_LIMIT })))
      if (deps.agentName() !== name) return
      // 三份按行 ID 去重合并（state 单值本不该重，防御性去重；不可变）。
      const byId = new Map<string, SessionSummary>()
      for (const page of pages) {
        for (const item of page) {
          if (!byId.has(item.id)) byId.set(item.id, item)
        }
      }
      const merged = [...byId.values()]
      open.value = merged
      openGroupCache.set(name, merged)
      hiddenIds.value = new Set()
    } catch {
      // best-effort：静默失败可接受（保留旧快照与乐观标记，不置错误态）。
    }
  }

  // 助手/层变化：用缓存（切回刚看过的助手不重拉）；轮次信号：绕过缓存。
  watch(
    () => `${deps.enabled() ? '1' : '0'}|${deps.agentName()}`,
    () => {
      void load(false)
    },
    { immediate: true },
  )
  watch(
    () => deps.refreshToken(),
    () => {
      void load(true)
    },
  )

  const rows = computed<SidebarRowView[]>(() => {
    const visible = open.value.filter((item) => !hiddenIds.value.has(item.id))
    return openConversationRows(assistantSessions(sessionsForTab(visible, 'chat'), deps.agentName()), new Date(), deps.t)
  })

  return { rows, hideUntilRefresh, reload: () => load(true) }
}
