<script setup lang="ts">
// 聊天式侧栏（票 45/52 的数据流原样保留；票 55 换观感与行解剖）。
// 自上而下——标题栏（对话 / 全屏 / 刷新 / 新对话）、远程对话 | 本机对话
// 两个页签、第一层助手列表、第二层该助手的会话树（返回 + 助手名 + “⋯”
// 菜单，停止全部收进菜单）。**选中的助手在路由里**（`agent` 查询参数，
// 由工作台传入/上抛）：返回就是去掉参数，系统返回键、刷新、深链都对得上。
//
// 桌面 ≥1280px（props.desktop）三栏：助手列表常驻成独立一列，旁边是树
// 列——此时没选助手就自动选“记住的助手（默认第一个）”并上抛 autoAgent
// （工作台 replace 路由，不叠历史）；900–1279px 维持两层钻取；窄屏抽屉
// （工作台负责）。树/分页的装配在 useChatSidebarTree，行级动作与停止在
// useChatSidebarActions；懒加载三层与小缓存（60 秒 / 200 条）语义不变。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { listAgentFolders, listAgentProxies, listClaudeSessions } from '@/api/endpoints'
import type { AgentFolder, AgentProxy, SessionSummary } from '@/api/schema'
import ChatActionPanel from '@/components/ChatActionPanel.vue'
import ChatAgentList from '@/components/ChatAgentList.vue'
import ChatNewConversationPanel from '@/components/ChatNewConversationPanel.vue'
import ChatSidebarTree from '@/components/ChatSidebarTree.vue'
import { folderIndexCache, resetChatSidebarCache } from '@/components/chatSidebarCache'
import {
  assistantActiveCount,
  assistantSessionCount,
  assistantSessions,
  hookSessionKeys,
  sessionsForTab,
} from '@/components/chatSidebarModel'
import { recallAgent } from '@/views/chatAgentMemory'
import { useChatSidebarTree } from '@/components/useChatSidebarTree'
import { useChatSidebarActions } from '@/components/useChatSidebarActions'
import { folderOptions, onlineAgents, proxyDisplayName } from '@/components/agentPanelModel'
import { isFullscreenSupported, toggleFullscreen } from '@/utils/fullscreen'

const props = defineProps<{
  // currentId 当前打开的会话行 ID（已知行高亮）。
  currentId: string
  // refreshToken 父层的轮次信号计数：变化时静默重拉第一页（状态保真）。
  refreshToken?: number
  // agentID 路由里选中的助手（`/chat?agent=<agent_id>`）；空串 = 助手
  // 列表层。层级只由这个值决定（票 52 修订）。
  agentID?: string
  // desktop 桌面三栏（票 55，≥1280px 由工作台传入）：助手列表常驻成独立
  // 一列；未选助手时自动选记住的助手（默认第一个）。
  desktop?: boolean
}>()

const emit = defineEmits<{
  open: [id: string]
  selectAgent: [id: string]
  backAgents: []
  // autoAgent 桌面三栏下的默认选中（记住的助手/第一个）：工作台 replace
  // 路由并记住，不叠历史条目。
  autoAgent: [id: string]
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
const fullscreenSupported = ref(isFullscreenSupported())

const agentList = computed(() => proxies.value ?? [])
const onlineList = computed(() => onlineAgents(agentList.value))
// selectedProxy 路由选中的助手：找不到（参数失效/旧服务端）就回到第一层。
const selectedProxy = computed(() => agentList.value.find((proxy) => proxy.agent_id === (props.agentID ?? '')))
// level 聊天页签的层级：assistant = 该助手的会话树；list = 助手列表。
const level = computed<'list' | 'assistant'>(() =>
  tab.value === 'chat' && selectedProxy.value !== undefined ? 'assistant' : 'list',
)
// isColumns 桌面三栏（票 55）：助手列 + 树列并排；旧服务端（proxies=null）
// 或加载中退回单列。
const isColumns = computed(
  () => props.desktop === true && tab.value === 'chat' && proxiesLoaded.value && proxies.value !== null,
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
})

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
// 重拉，清空两处缓存与分页；展开中的目录重取第一页。
async function refreshAll(): Promise<void> {
  resetChatSidebarCache()
  treeCtl.resetPages() // 审查②：保留展开，展开中的目录重取第一页
  await loadProxies()
  await loadSessions()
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

// —— 桌面三栏的默认选中（票 55）——
// 记住上次选中的助手（默认第一个）：localStorage 记 agent_id，选不中（下线/
// 删除）就落第一个。未选时才触发；工作台收到 autoAgent 后 replace 路由。
watch(
  () => [props.desktop === true, proxiesLoaded.value, props.agentID ?? ''] as const,
  ([desktop, loaded, current]) => {
    if (!desktop || !loaded || current !== '' || tab.value !== 'chat') return
    const agents = agentList.value
    if (agents.length === 0 || proxies.value === null) return
    const stored = recallAgent()
    const remembered = agents.some((proxy) => proxy.agent_id === stored) ? stored : ''
    emit('autoAgent', remembered !== '' ? remembered : agents[0]!.agent_id)
  },
)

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
  <aside
    class="chat-sidebar"
    :class="{ 'chat-sidebar--columns': isColumns }"
    data-testid="chat-side"
  >
    <!-- 助手列（票 55）：标题栏（对话/全屏/刷新/新对话）+ 页签 + 助手列表。
         桌面三栏时常驻成独立一列；单列时自上而下。 -->
    <div class="chat-sidebar__col chat-sidebar__col--agents">
      <header class="chat-sidebar__head">
        <h1 class="chat-sidebar__title" data-testid="chat-sidebar-title">{{ t('chatSidebar.title') }}</h1>
        <div class="chat-sidebar__actions">
          <button
            v-if="fullscreenSupported"
            type="button"
            class="chat-sidebar__icon"
            :aria-label="t('chatSidebar.fullscreen')"
            :title="t('chatSidebar.fullscreen')"
            data-testid="chat-fullscreen"
            @click="toggleFullscreen"
          ><van-icon name="fullscreen" /></button>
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
           进行中”（离线写“离线”）；单列只在第一层出现，桌面三栏时常驻。
           没有助手时空态引导去接入码页。 -->
      <ChatAgentList
        v-if="tab === 'chat' && proxiesLoaded && proxies !== null && (level === 'list' || isColumns)"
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
          v-if="!isColumns"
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
        @toggle="treeCtl.toggleFolder"
        @open="actions.openRow"
        @stop="actions.stopRow"
        @load-more="treeCtl.loadMore"
        @scroll="treeCtl.onTreeScroll"
        @new-conversation="newOpen = true"
      />
    </div>

    <!-- 底部动作面板与新建面板。 -->
    <ChatActionPanel
      :row="actions.actionRow.value"
      :busy="actions.actionBusy.value"
      @continue="actions.continueRow"
      @takeover="actions.takeoverRow"
      @fork="actions.forkRow"
      @close="actions.closeAction"
    />
    <ChatNewConversationPanel :open="newOpen" :agents="onlineList" @close="newOpen = false" @created="onCreated" />
  </aside>
</template>

<style lang="scss" scoped>
// 侧栏（票 55）：窄屏占满整幅；≥900px 由工作台放进左栏；桌面三栏时内部
// 再分“助手列 | 树列”两栏（grid）。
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

  // 桌面三栏（票 55）：固定基准宽 520px（助手列 232 + 树列 288，与效果
  // 图同源）——不再与主区对半分，跨过 1280px 时也不会从 300px 跳到 50%
  //（审查①）。助手列吃固定轨，树列吃余下宽度，两列各自滚动。
  &--columns {
    flex: 0 0 auto;
    width: 520px;
    display: grid;
    grid-template-columns: minmax(208px, 232px) minmax(0, 1fr);
  }

  &__col {
    display: flex;
    flex-direction: column;
    min-height: 0;
    min-width: 0;

    &--tree {
      flex: 1;
    }

    // 三栏时树列在右；单列（本机页签）时它自然排在标题栏之下。
    .chat-sidebar--columns &--agents {
      border-right: 1px solid var(--border);
    }
  }

  &__head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    height: 52px;
    flex: none;
    padding: 0 var(--sp-3);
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
    height: 52px;
    flex: none;
    padding: 0 var(--sp-2);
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
