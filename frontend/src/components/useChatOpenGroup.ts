// 置顶组“打开着的对话”的数据装配（票 60，spec 决策 67；票 68 统一对话：
// 数据源换成 GET /agent/conversations?agent_id=&open=1）：该助手名下还占
// 着进程的对话（网页行未结束），limit 100，行序在 chatSidebarModel 的
// openConversationRows 里排好。切换助手与轮次信号（refreshToken）变化时
// 重取；缓存按 agent_id，短时小缓存（与 resumablePageCache 同款做法）——
// 路由来回重挂侧栏不重拉。
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { ComputedRef } from 'vue'
import { listConversations } from '@/api/agentConversations'
import type { Conversation } from '@/api/conversationSchema'
import type { ResumableSession } from '@/api/schema'
import { createMemoryCache } from '@/utils/memoryCache'
import { openConversationRows, type SidebarRowView } from '@/components/chatSidebarModel'
import type { Translate } from '@/components/chatWorkspaceModel'

// OPEN_PAGE_LIMIT 打开着的对话单页上限（服务端上限 100）。
const OPEN_PAGE_LIMIT = 100

// openGroupCache：agent_id → 该助手打开着的对话快照。模块级——路由来回
// 会重挂侧栏，实例内的缓存活不过一次导航；60 秒 TTL 与条数上限用默认值。
const openGroupCache = createMemoryCache<string, Conversation[]>()

// resetOpenGroupCache 清空置顶组的快照缓存：手动刷新可调（与
// resetChatSidebarCache 同一角色），测试也用它隔离用例。
export function resetOpenGroupCache(): void {
  openGroupCache.clear()
}

export interface ChatOpenGroupDeps {
  // agentID 选中助手的 agent_id（接口按它取列表）。
  agentID: () => string
  // enabled 置顶组只在第二层取数。
  enabled: () => boolean
  // refreshToken 父层的轮次信号计数：变化时跳过缓存重取（状态保真）。
  refreshToken: () => number
  // matchedByKey 目录分页里的电脑条目（键 = conversation_id）：置顶组按
  // 它补回第一句话（与树同一把尺，不为它另发请求）。
  matchedByKey: () => ReadonlyMap<string, ResumableSession>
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
  // open 最近一次快照。取数失败保留旧快照——置顶组是辅助视图，树里的已
  // 知行仍可用（与 reloadSessionsQuiet 同一取舍，不闪空、不弹错）。
  const open = ref<Conversation[]>([])
  // hiddenIds 结束成功后的乐观摘行标记（票 60）：点“结束”到状态事件/强
  // 刷回流之间有个窗口，快照还是旧的，行会多留一会儿——本地先摘掉。标记
  // 只由定时器那次强刷成功落定时解除，其余取数一律不动它：运行中的行点结
  // 束会先收到自己的 result 轮次信号，那时它还是 running，早清标记会让行
  // 闪回。取数失败也不清——结束已成功（204），旧行不该闪回。
  const hiddenIds = ref<ReadonlySet<string>>(new Set())

  // requestSeq 请求序号：每次真正发请求前 +1；回应回来时序号不是最新就
  // 丢弃（不落快照、不落缓存、不动标记）。结束前已在途的旧请求若晚于定
  // 时强刷返回，不能把旧快照塞回缓存。
  let requestSeq = 0

  // hide 把一条行标记成本地已摘（不可变替换）。
  function hide(rowId: string): void {
    hiddenIds.value = new Set([...hiddenIds.value, rowId])
  }

  // refreshTimer 结束后的延迟强刷（卸载即清，不在组件死后回写状态）。
  let refreshTimer: number | undefined

  onBeforeUnmount(() => {
    if (refreshTimer !== undefined) window.clearTimeout(refreshTimer)
  })

  // hideUntilRefresh 结束成功的乐观收尾（票 60）：把当前助手缓存里的这条
  // 摘掉（别的助手的快照不动）+ 本地摘行 + 延迟 delayMs 后强刷一次。立即
  // 强刷多半还是旧数据（进程退出、代理上报、服务器收敛都要时间）；那次强
  // 刷成功落定才解除标记，以服务端为准——被新消息重新打开的行会回来。
  function hideUntilRefresh(rowId: string, delayMs: number): void {
    const agentId = deps.agentID()
    if (agentId !== '') {
      const cached = openGroupCache.get(agentId)
      if (cached !== undefined) openGroupCache.set(agentId, cached.filter((item) => item.id !== rowId))
    }
    hide(rowId)
    if (refreshTimer !== undefined) window.clearTimeout(refreshTimer)
    refreshTimer = window.setTimeout(() => {
      refreshTimer = undefined
      void load(true, true)
    }, delayMs)
  }

  // load 取一次快照：force=false 先查缓存；force=true（轮次信号）绕过
  // 缓存直取。settleHidden 只给定时器那次强刷用——它是唯一解除乐观标记
  // 的路径。助手切换在途的回应按 agent_id 拦下；序号不是最新的迟到回应丢弃。
  async function load(force: boolean, settleHidden = false): Promise<void> {
    const agentId = deps.agentID()
    if (!deps.enabled() || agentId === '') return
    if (!force) {
      const cached = openGroupCache.get(agentId)
      if (cached !== undefined) {
        open.value = cached
        return
      }
    }
    const mySeq = ++requestSeq
    try {
      const page = await listConversations({ agent_id: agentId, open: 1, limit: OPEN_PAGE_LIMIT })
      // 迟到的旧回应：已有更新的请求在途/已落定，丢弃（不落缓存、不清标记）。
      if (mySeq !== requestSeq) return
      if (deps.agentID() !== agentId) return
      open.value = page.items
      openGroupCache.set(agentId, page.items)
      if (settleHidden) hiddenIds.value = new Set()
    } catch {
      // best-effort：静默失败可接受（保留旧快照与乐观标记，不置错误态）。
    }
  }

  // 助手切换：乐观标记属于上一个助手的行，换人即作废（同一个人切走再切回
  // 时，行以服务端快照为准，不该被旧标记永久藏住）。
  watch(
    () => deps.agentID(),
    () => {
      hiddenIds.value = new Set()
    },
  )

  // 助手/层变化：用缓存（切回刚看过的助手不重拉）；轮次信号：绕过缓存。
  watch(
    () => `${deps.enabled() ? '1' : '0'}|${deps.agentID()}`,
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
    return openConversationRows(visible, new Date(), deps.t, deps.matchedByKey())
  })

  return { rows, hideUntilRefresh, reload: () => load(true) }
}