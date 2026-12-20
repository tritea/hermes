<script setup lang="ts">
// 聊天式侧栏（票 45/52 的数据流原样保留；票 55 换观感与行解剖）。
// 自上而下——标题栏（对话 / 全屏 / 刷新 / 新对话）、远程对话 | 本机对话
// 两个页签、第一层助手列表、第二层该助手的会话树（返回 + 助手名 + 全屏
// + “⋯”菜单，停止全部收进菜单）。**选中的助手在路由里**（`agent` 查询参数，
// 由工作台传入/上抛）：返回就是去掉参数，系统返回键、刷新、深链都对得上。
//
// 票 55 修订：桌面不再三栏，侧栏内部与手机同构——单列两层钻取（助手下钻
// 到树、返回回列表）；桌面 ≥900px 时侧栏固定 300px 在左，窄屏抽屉由工作台
// 负责。树/分页的装配在 useChatSidebarTree，行级动作与停止在
// useChatSidebarActions；懒加载三层与小缓存（60 秒 / 200 条）语义不变。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { listAgentFolders, listAgentProxies, listClaudeSessions } from '@/api/endpoints'
import type { AgentFolder, AgentProxy, ResumableSession, SessionSummary } from '@/api/schema'
import ChatActionPanel from '@/components/ChatActionPanel.vue'
import ChatAgentList from '@/components/ChatAgentList.vue'
import ChatFullscreenButton from '@/components/ChatFullscreenButton.vue'
import ChatNewConversationPanel from '@/components/ChatNewConversationPanel.vue'
import ChatOpenGroup from '@/components/ChatOpenGroup.vue'
import ChatSidebarTree from '@/components/ChatSidebarTree.vue'
import { folderIndexCache, resetChatSidebarCache } from '@/components/chatSidebarCache'
import {
  assistantActiveCount,
  assistantSessionCount,
  assistantSessions,
  hookSessionKeys,
  sessionsForTab,
} from '@/components/chatSidebarModel'
import { useChatSidebarTree } from '@/components/useChatSidebarTree'
import { useChatSidebarActions } from '@/components/useChatSidebarActions'
import { useChatOpenGroup, resetOpenGroupCache } from '@/components/useChatOpenGroup'
import { onlineAgents, proxyDisplayName } from '@/components/agentPanelModel'
import { pickFollowAgent } from '@/components/chatViewModel'

const props = defineProps<{
  // currentId 当前打开的会话行 ID（已知行高亮）。
  currentId: string
  // refreshToken 父层的轮次信号计数：变化时静默重拉第一页（状态保真）。
  refreshToken?: number
  // agentID 路由里选中的助手（`/chat?agent=<agent_id>`）；空串 = 助手
  // 列表层。层级只由这个值决定（票 52 修订）。
  agentID?: string
}>()

const emit = defineEmits<{
  open: [id: string]
  selectAgent: [id: string]
  backAgents: []
}>()

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()

// SESSION_PAGE_LIMIT 会话首页的页大小（票 45：只取第一页，按页签过滤）。
const SESSION_PAGE_LIMIT = 50

type LoadState = 'loading' | 'ready' | 'error'

const tab = ref<'chat' | 'local'>('chat')
const proxies = ref<AgentProxy[] | null>(null)
// proxiesLoaded 区分“还在拉”与“旧服务端没有该端点”（null）：加载完成前
// 不渲染任何一层，避免先闪一下旧形态的树再切成助手列表。
const proxiesLoaded = ref(false)
const sessions = ref<SessionSummary[]>([])
const sessionsState = ref<LoadState>('loading')
const folderIndex = ref<AgentFolder[]>([])
const folderState = ref<'idle' | 'loading' | 'ready' | 'error'>('idle')
const newOpen = ref(false)
const menuOpen = ref(false)
const menuWrapRef = ref<HTMLElement | null>(null)

const agentList = computed(() => proxies.value ?? [])
const onlineList = computed(() => onlineAgents(agentList.value))
// selectedProxy 路由选中的助手：找不到（参数失效/旧服务端）就回到第一层。
const selectedProxy = computed(() => agentList.value.find((proxy) => proxy.agent_id === (props.agentID ?? '')))
// level 聊天页签的层级：assistant = 该助手的会话树；list = 助手列表。
const level = computed<'list' | 'assistant'>(() =>
  tab.value === 'chat' && selectedProxy.value !== undefined ? 'assistant' : 'list',
)
// showTreeCol 树列：本机页签照常；聊天页签在第二层；旧服务端回落旧形态。
const showTreeCol = computed(
  () =>
    tab.value === 'local' ||
    level.value === 'assistant' ||
    (tab.value === 'chat' && proxiesLoaded.value && proxies.value === null),
)
const noAgents = computed(() => proxies.value !== null && proxies.value.length === 0)
// 助手离线或文件夹索引取不到：第二层给一行提示，已有行照常显示。
const offlineHint = computed(() => {
  if (tab.value !== 'chat' || level.value !== 'assistant') return false
  if (folderState.value === 'error') return true
  return selectedProxy.value?.online !== true
})

// tabSessions 当前页签的会话（聊天=远程来源；本机=hook 来源）。票 52：
// 聊天页签再按选中助手收窄；本机页签不受影响。
const tabSessions = computed(() => {
  const scoped = sessionsForTab(sessions.value, tab.value)
  if (tab.value !== 'chat') return scoped
  return assistantSessions(scoped, selectedProxy.value?.name ?? '')
})

// hiddenHookKeys 已加载 hook 会话的键（票 47 兜底）：命中的电脑条目在聊天
// 页签不渲染（它们归“本机对话”）。
const hiddenHookKeys = computed(() => hookSessionKeys(sessions.value))

// agentCounts / activeCounts 助手行“N 个对话 · M 个进行中”的数据源（票
// 55；审查④ 进行中把 waiting 一并算入）：按 token_name 对照助手名，列表
// 首页现成字段，不新增请求。M 与快照取大（快照是权威总数，首页分页可能
// 只看到其中一部分）。
const agentCounts = computed<Record<string, number>>(() => {
  const counts: Record<string, number> = {}
  for (const proxy of agentList.value) {
    counts[proxy.agent_id] = assistantSessionCount(sessionsForTab(sessions.value, 'chat'), proxyDisplayName(proxy))
  }
  return counts
})

const activeCounts = computed<Record<string, number>>(() => {
  const counts: Record<string, number> = {}
  for (const proxy of agentList.value) {
    counts[proxy.agent_id] = assistantActiveCount(sessionsForTab(sessions.value, 'chat'), proxyDisplayName(proxy))
  }
  return counts
})

// rowBusyIds 行级停止的 busy 集（票 55 审查 ⑫）：在途与已落定（状态尚未
// 回流）的行都保持按钮不可再点。
const rowBusyIds = computed<ReadonlySet<string>>(() => new Set([...actions.stoppingIds.value, ...actions.stoppedIds.value]))
// endBusyIds 行级结束的 busy 集（票 60）：结束键在途禁用防重复。
const endBusyIds = computed<ReadonlySet<string>>(() => actions.endingIds.value)

// —— 会话树（装配与分页在 useChatSidebarTree）——
const treeCtl = useChatSidebarTree({
  agentID: () => props.agentID ?? '',
  tab: () => tab.value,
  selectedProxy: () => selectedProxy.value,
  tabSessions: () => tabSessions.value,
  folderIndex: () => folderIndex.value,
  hiddenKeys: () => hiddenHookKeys.value,
  t,
  toast: (message) => showToast(message),
})

// resumableByKey 目录分页里的电脑条目（session_id = 会话键）：置顶组的行按
// 它补回第一句话——与树里已知行的匹配同一把尺，不另发请求；没展开过的
// 目录拿不到就保持“未命名对话”。
const resumableByKey = computed<ReadonlyMap<string, ResumableSession>>(() => {
  const out = new Map<string, ResumableSession>()
  for (const page of Object.values(treeCtl.pages.value)) {
    for (const item of page.items) {
      if (!out.has(item.session_id)) out.set(item.session_id, item)
    }
  }
  return out
})

// —— 置顶组“打开着的对话”（票 60）：只在聊天页签的第二层取数；数据源
//    与缓存装在 useChatOpenGroup。 ——
const openGroup = useChatOpenGroup({
  agentName: () => (selectedProxy.value === undefined ? '' : proxyDisplayName(selectedProxy.value)),
  enabled: () => tab.value === 'chat' && level.value === 'assistant',
  refreshToken: () => props.refreshToken ?? 0,
  matchedByKey: () => resumableByKey.value,
  t,
})

// END_REFRESH_DELAY_MS 结束后的延迟强刷等待：进程退出、代理上报 exited、
// 服务器收敛行状态都要一点时间，立即强刷多半还是旧数据。
const END_REFRESH_DELAY_MS = 1500

// —— 行级动作与停止（useChatSidebarActions）——
const actions = useChatSidebarActions({
  selectedProxy: () => selectedProxy.value,
  t,
  toast: (message) => showToast(message),
  openSession: (id) => emit('open', id),
  afterStopAll: () => {
    treeCtl.resetPages() // 审查②：保留展开，各目录重取第一页
    void reloadSessionsQuiet()
  },
  // afterEnded 结束成功（票 60）：轮次信号不覆盖 session_ended/状态变化，
  // 行不会自己从置顶组消失——置顶组由 hideUntilRefresh 乐观摘行并延迟强
  // 刷（返回后以服务端为准）；树里的行状态走静默重拉。
  afterEnded: (rowId) => {
    void reloadSessionsQuiet()
    openGroup.hideUntilRefresh(rowId, END_REFRESH_DELAY_MS)
  },
})

// followTarget 看进展目标（票 65）：动作者面板按选中助手与动作所在目录
// 判定（允许的文件夹命中、离线也可选；多助手/目录越界时禁用并说明）。
const followTarget = computed(() =>
  pickFollowAgent(selectedProxy.value === undefined ? [] : [selectedProxy.value], actions.actionFolder.value),
)

// —— 数据加载：会话第一页、代理、文件夹索引 ——

// loadSessions 拉会话第一页：失败 toast 服务端消息并给重试入口。
async function loadSessions(): Promise<void> {
  sessionsState.value = 'loading'
  try {
    sessions.value = await listClaudeSessions({ limit: SESSION_PAGE_LIMIT })
    sessionsState.value = 'ready'
  } catch (err) {
    sessionsState.value = 'error'
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// reloadSessionsQuiet 轮次信号后的静默重拉：失败保留旧行，不闪 loading。
async function reloadSessionsQuiet(): Promise<void> {
  try {
    sessions.value = await listClaudeSessions({ limit: SESSION_PAGE_LIMIT })
  } catch {
    // best-effort：静默失败可接受。
  }
}

// loadProxies 拉助手面板：404/失败按不可用收（聊天页签回落旧形态）。
// 第二层时顺带取该助手的文件夹索引。
async function loadProxies(): Promise<void> {
  try {
    proxies.value = await listAgentProxies()
  } catch {
    proxies.value = null
  } finally {
    proxiesLoaded.value = true
  }
  if (tab.value === 'chat' && (props.agentID ?? '') !== '') void loadFolderIndex()
}

// loadFolderIndex 取选中助手的轻量文件夹索引（缓存命中直接用）：离线/失败
// 按空索引收并置 error——提示行说明“文件夹列表暂时取不到”，不阻塞已知行。
async function loadFolderIndex(): Promise<void> {
  const agentId = props.agentID ?? ''
  if (agentId === '') {
    folderIndex.value = []
    folderState.value = 'idle'
    return
  }
  const cached = folderIndexCache.get(agentId)
  if (cached !== undefined) {
    folderIndex.value = cached
    folderState.value = 'ready'
    return
  }
  folderState.value = 'loading'
  try {
    const rows = await listAgentFolders(agentId)
    if ((props.agentID ?? '') !== agentId) return
    folderIndex.value = rows
    folderIndexCache.set(agentId, rows)
    folderState.value = 'ready'
  } catch {
    if ((props.agentID ?? '') !== agentId) return
    folderIndex.value = []
    folderState.value = 'error'
  }
}

// watch agentID（票 52 修订）：路由切换助手时清空展开与分页（缓存不清），
// 并取新助手的文件夹索引。返回列表层时索引清空。展开状态与分页状态在
// useChatSidebarTree，这里只触发。
watch(
  () => props.agentID ?? '',
  (next) => {
    treeCtl.reset()
    menuOpen.value = false
    if (next !== '' && tab.value === 'chat') void loadFolderIndex()
    else {
      folderIndex.value = []
      folderState.value = 'idle'
    }
  },
)

// —— 刷新 ——

// refreshAll 手动刷新（票 45 能力保留）：助手、会话第一页与文件夹索引都
// 重拉，清空两处缓存与分页；展开中的目录重取第一页。票 60：置顶组快照
// 缓存一并清掉并绕缓存强刷一次。
async function refreshAll(): Promise<void> {
  resetChatSidebarCache()
  resetOpenGroupCache()
  treeCtl.resetPages() // 审查②：保留展开，展开中的目录重取第一页
  await loadProxies()
  await loadSessions()
  void openGroup.reload()
  for (const path of treeCtl.expandedRealPaths()) void treeCtl.ensureFirstPage(path)
}

function goAccess(): void {
  void router.push('/tokens')
}

// onStopAll “⋯”菜单里的停止全部（票 55）：菜单项收起后走既有确认流程。
async function onStopAll(): Promise<void> {
  menuOpen.value = false
  await actions.stopAll()
}

// 停止落定的解除（评审）：列表刷新后行不再处于 running/waiting（或被移除）
// 就清掉按住标记——下一轮再进入运行态时停止键照常可用。
watch(sessions, (next) => {
  const { stoppedIds } = actions
  if (stoppedIds.value.size === 0) return
  const active = new Set(
    next.filter((item) => item.state === 'running' || item.state === 'waiting').map((item) => item.id),
  )
  const kept = [...stoppedIds.value].filter((id) => active.has(id))
  if (kept.length !== stoppedIds.value.size) stoppedIds.value = new Set(kept)
})

// onCreated 新对话创建成功：收起面板并进入新会话。
function onCreated(id: string): void {
  newOpen.value = false
  emit('open', id)
}

// —— “⋯”菜单的收起（票 55 审查 ⑪）：点外面或 Esc 收起；监听只在开着
// 的时候挂，关闭/卸载即摘。 ——
function onDocPointerDown(event: Event): void {
  const el = menuWrapRef.value
  if (el !== null && event.target instanceof Node && el.contains(event.target)) return
  menuOpen.value = false
}

function onDocKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') menuOpen.value = false
}

watch(menuOpen, (open) => {
  if (open) {
    document.addEventListener('pointerdown', onDocPointerDown, true)
    document.addEventListener('keydown', onDocKeydown)
  } else {
    document.removeEventListener('pointerdown', onDocPointerDown, true)
    document.removeEventListener('keydown', onDocKeydown)
  }
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocPointerDown, true)
  document.removeEventListener('keydown', onDocKeydown)
})

// 抽屉/主区里点开一条对话（currentId 变化）或切页签时，菜单一并收起
//（审查⑪：抽屉关闭后不留开着的浮层）。
watch(() => props.currentId, () => {
  menuOpen.value = false
})

watch(tab, (next) => {
  if (next === 'chat' && folderState.value === 'idle') void loadFolderIndex()
})

watch(
  () => props.refreshToken ?? 0,
  () => {
    void reloadSessionsQuiet()
  },
)

onMounted(() => {
  void loadProxies()
  void loadSessions()
})
</script>

<template>
  <aside class="chat-sidebar" data-testid="chat-side">
    <!-- 助手列（票 55）：标题栏（对话/全屏/刷新/新对话）+ 页签 + 助手列表
         （只在第一层渲染；进入助手后由树列接管）。 -->
    <div class="chat-sidebar__col chat-sidebar__col--agents">
      <header class="chat-sidebar__head">
        <h1 class="chat-sidebar__title" data-testid="chat-sidebar-title">{{ t('chatSidebar.title') }}</h1>
        <div class="chat-sidebar__actions">
          <!-- 全屏钮（共享组件）。票 61 起环境不支持也照样渲染，点击给一
               句说明。侧栏只有这一颗：第二层头部不再放全屏钮（票 61 审
               查：窄屏与 /chat?agent= 下两层头部上下叠着，两颗会撞车）。 -->
          <ChatFullscreenButton testid="chat-fullscreen" />
          <button
            type="button"
            class="chat-sidebar__icon"
            :aria-label="t('chatSidebar.refresh')"
            :title="t('chatSidebar.refresh')"
            data-testid="chat-refresh"
            @click="refreshAll"
          ><van-icon name="replay" /></button>
          <van-button size="small" plain round type="primary" data-testid="chat-new-session" @click="newOpen = true">
            {{ t('chatSidebar.newConversation') }}
          </van-button>
        </div>
      </header>

      <!-- 分段切换：远程对话 | 本机对话（票 55 用语；两个来源不混）。 -->
      <div class="chat-sidebar__tabs" role="tablist">
        <button
          type="button"
          role="tab"
          class="chat-sidebar__tab"
          :class="{ 'chat-sidebar__tab--active': tab === 'chat' }"
          :aria-selected="tab === 'chat' ? 'true' : 'false'"
          data-testid="chat-tab-chat"
          @click="tab = 'chat'"
        >{{ t('chatSidebar.tabChat') }}</button>
        <button
          type="button"
          role="tab"
          class="chat-sidebar__tab"
          :class="{ 'chat-sidebar__tab--active': tab === 'local' }"
          :aria-selected="tab === 'local' ? 'true' : 'false'"
          data-testid="chat-tab-local"
          @click="tab = 'local'"
        >{{ t('chatSidebar.tabLocal') }}</button>
      </div>

      <!-- 第一层（票 52/55）：助手列表——在线点 + 名称 + “N 个对话 · M 个
           进行中”（离线写“离线”）；只在第一层出现（桌面与手机同构）。
           没有助手时空态引导去接入码页。 -->
      <ChatAgentList
        v-if="tab === 'chat' && proxiesLoaded && proxies !== null && level === 'list'"
        :proxies="noAgents ? [] : agentList"
        :counts="agentCounts"
        :active-counts="activeCounts"
        :selected-id="props.agentID ?? ''"
        @select="(id) => emit('selectAgent', id)"
        @open-access="goAccess"
      />
    </div>

    <!-- 树列：第二层头部（返回 + 在线点 + 助手名 + “⋯”菜单）；菜单里是
         “停止全部远程对话”（票 55：不再常驻占位）。 -->
    <div v-if="showTreeCol" class="chat-sidebar__col chat-sidebar__col--tree">
      <header
        v-if="tab === 'chat' && level === 'assistant' && selectedProxy !== undefined"
        class="chat-sidebar__level"
        data-testid="chat-agent-header"
      >
        <button
          type="button"
          class="chat-sidebar__back"
          :aria-label="t('common.back')"
          data-testid="chat-agent-back"
          @click="emit('backAgents')"
        >
          <van-icon name="arrow-left" />
        </button>
        <span class="chat-sidebar__agent-title" data-testid="chat-agent-title">
          <span
            class="chat-sidebar__agent-dot"
            :data-online="selectedProxy.online === true ? 'true' : 'false'"
            aria-hidden="true"
          ></span>{{ proxyDisplayName(selectedProxy) }}
        </span>
        <!-- 审查⑪：离线时“停止全部”没有意义——整个菜单按钮不渲染；按钮
             带 aria-haspopup/expanded，点外面或 Esc 收起（见脚本侧监听）。 -->
        <div v-if="selectedProxy.online === true" ref="menuWrapRef" class="chat-sidebar__menu-wrap">
          <button
            type="button"
            class="chat-sidebar__icon"
            :aria-label="t('chatSidebar.more')"
            :title="t('chatSidebar.more')"
            aria-haspopup="menu"
            :aria-expanded="menuOpen ? 'true' : 'false'"
            data-testid="chat-agent-menu"
            @click="menuOpen = !menuOpen"
          >
            <!-- 内联 SVG“⋯”（票 55：不引入图标库）。 -->
            <svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
              <circle cx="3.2" cy="8" r="1.4" />
              <circle cx="8" cy="8" r="1.4" />
              <circle cx="12.8" cy="8" r="1.4" />
            </svg>
          </button>
          <div v-if="menuOpen" class="chat-sidebar__menu" role="menu">
            <button
              v-if="selectedProxy.online === true"
              type="button"
              class="chat-sidebar__menu-item"
              :disabled="actions.stoppingAll.value"
              role="menuitem"
              data-testid="chat-stop-all"
              @click="onStopAll"
            >{{ t('agentPanel.stopAll') }}</button>
          </div>
        </div>
      </header>

      <!-- 离线/索引失败：第二层一行提示，不阻塞已有行（票 45）。 -->
      <p v-if="offlineHint" class="chat-sidebar__hint" data-testid="chat-agent-offline">{{ t('chatSidebar.foldersOffline') }}</p>

      <!-- 置顶组“打开着的对话”（票 60）：该助手名下还占着进程的对话平铺
           在树的最上面，活跃在前空闲在后；空组整组不渲染。 -->
      <ChatOpenGroup
        v-if="tab === 'chat' && level === 'assistant' && openGroup.rows.value.length > 0"
        :rows="openGroup.rows.value"
        :current-id="props.currentId"
        :stopping-ids="rowBusyIds"
        :ending-ids="endBusyIds"
        @open="(row) => actions.openRow(row, '')"
        @stop="actions.stopRow"
        @end="actions.endRow"
      />

      <!-- 首页加载失败：错误态与重试（树自己的骨架/空态在 ChatSidebarTree）。 -->
      <div v-if="sessionsState === 'error'" class="chat-sidebar__error" data-testid="chat-list-error">
        <p class="chat-sidebar__error-text">{{ t('common.loadFailed') }}</p>
        <van-button size="small" plain type="primary" data-testid="chat-list-retry" @click="loadSessions">
          {{ t('common.retry') }}
        </van-button>
      </div>
      <ChatSidebarTree
        v-else
        class="chat-sidebar__tree"
        :sections="treeCtl.sections.value"
        :loading="sessionsState === 'loading'"
        :local="tab === 'local'"
        :current-id="props.currentId"
        :stopping-ids="rowBusyIds"
        :ending-ids="endBusyIds"
        @toggle="treeCtl.toggleFolder"
        @open="actions.openRow"
        @stop="actions.stopRow"
        @end="actions.endRow"
        @load-more="treeCtl.loadMore"
        @scroll="treeCtl.onTreeScroll"
        @new-conversation="newOpen = true"
      />
    </div>

    <!-- 底部动作面板与新建面板。 -->
    <ChatActionPanel
      :row="actions.actionRow.value"
      :busy="actions.actionBusy.value"
      :follow-target="followTarget"
      :agent-online="selectedProxy?.online === true"
      @continue="actions.continueRow"
      @takeover="actions.takeoverRow"
      @fork="actions.forkRow"
      @view="actions.viewRow"
      @close="actions.closeAction"
    />
    <ChatNewConversationPanel :open="newOpen" :agents="onlineList" @close="newOpen = false" @created="onCreated" />
  </aside>
</template>

<style lang="scss" scoped>
// 侧栏（票 55 修订）：窄屏占满整幅；≥900px 由工作台放进左栏，固定 300px。
// 内部始终是一列两层钻取（助手列表 ↔ 树），不再并排三栏。
.chat-sidebar {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--surface);

  @media (min-width: 900px) {
    flex: 0 0 300px;
    width: 300px;
    border-right: 1px solid var(--border);
  }

  &__col {
    display: flex;
    flex-direction: column;
    min-height: 0;
    min-width: 0;

    &--tree {
      flex: 1;
    }
  }

  &__head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    // 顶部安全区（viewport-fit=cover）：侧栏头部是聊天页最顶上的一条，
    // 让出刘海/状态栏，背景照样铺满屏顶。
    height: calc(52px + env(safe-area-inset-top, 0px));
    flex: none;
    padding: env(safe-area-inset-top, 0px) var(--sp-3) 0;
    border-bottom: 1px solid var(--border);
  }

  &__title {
    flex: 1;
    min-width: 0;
    margin: 0;
    font-size: var(--fs-17);
    font-weight: 600;
    color: var(--ink-1);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  &__actions {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
  }

  // 图标按钮（全屏/刷新/⋯）：与 AppHeader 的圆形按钮同族。透明点击扩
  // 展区（审查⑧）：32px 的图标钮扩到触屏目标尺寸。
  &__icon {
    position: relative;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 32px;
    height: 32px;
    flex: none;
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--ink-2);
    font-size: 17px;
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &::before {
      content: '';
      position: absolute;
      inset: -8px;
    }

    &:hover {
      background: var(--surface-2);
      color: var(--ink-1);
    }

    &:focus-visible {
      outline: 2px solid var(--accent-ring);
    }
  }

  // 分段切换：安静的两段文字，选中项强调色 + 细底边。
  &__tabs {
    display: flex;
    gap: var(--sp-4);
    flex: none;
    padding: 0 var(--sp-3);
    border-bottom: 1px solid var(--border);
  }

  &__tab {
    border: none;
    background: transparent;
    padding: 10px 1px 8px;
    font-size: var(--fs-13);
    color: var(--ink-3);
    cursor: pointer;
    border-bottom: 2px solid transparent;
    transition: color var(--dur) var(--ease), border-color var(--dur) var(--ease);

    &--active {
      color: var(--ink-1);
      font-weight: 600;
      border-bottom-color: var(--accent);
    }
  }

  // 第二层头部（票 55）：返回 + 在线点 + 助手名 + “⋯”菜单。
  &__level {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    // 与标题栏同口径：第二层头部出现在列表顶层时同样要避开刘海。
    height: calc(52px + env(safe-area-inset-top, 0px));
    flex: none;
    padding: env(safe-area-inset-top, 0px) var(--sp-2) 0;
    border-bottom: 1px solid var(--border);
  }

  &__back {
    position: relative;
    display: flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    width: 32px;
    height: 32px;
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--ink-2);
    font-size: 16px;
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &::before {
      content: '';
      position: absolute;
      inset: -8px;
    }

    &:hover {
      background: var(--surface-2);
      color: var(--ink-1);
    }
  }

  &__agent-title {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    font-size: var(--fs-15);
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__agent-dot {
    flex: none;
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--ink-4);

    &[data-online='true'] {
      background: var(--success);
    }
  }

  // “⋯”菜单（票 55）：右对齐的小浮层，一项“停止全部远程对话”。
  &__menu-wrap {
    position: relative;
    flex: none;
  }

  &__menu {
    position: absolute;
    right: 0;
    top: calc(100% + 4px);
    z-index: 30;
    min-width: 168px;
    padding: var(--sp-1);
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-md);
  }

  &__menu-item {
    display: block;
    width: 100%;
    border: none;
    background: transparent;
    border-radius: var(--radius-sm);
    padding: 8px var(--sp-2);
    font-size: var(--fs-13);
    color: var(--ink-2);
    text-align: left;
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &:hover:not(:disabled) {
      background: var(--danger-tint);
      color: var(--danger);
    }

    &:disabled {
      opacity: 0.5;
      cursor: default;
    }
  }

  &__hint {
    margin: 0;
    padding: var(--sp-1) var(--sp-3);
    flex: none;
    font-size: var(--fs-12);
    color: var(--ink-3);
    border-bottom: 1px solid var(--border);
  }

  &__tree {
    flex: 1;
    min-height: 0;
  }

  &__error {
    padding: var(--sp-4) var(--sp-3);
    text-align: center;
  }

  &__error-text {
    margin: 0 0 var(--sp-2);
    font-size: var(--fs-12);
    color: var(--ink-3);
  }
}
</style>
