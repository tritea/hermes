<script setup lang="ts">
// 对话工作台（remote-agent 票 08，spec 3.5/4.4）：点开一个远程会话进入
// 独立对话视图——桌面（≥900px）双栏，左栏会话列表随点随切（路由参数
// /chat/:id 驱动，不整页刷新），右侧全高聊天主区（messenger 气泡 + 贴底
// 跟随 + 流式气泡，见 SessionChatPanel）；窄屏单栏两态（列表 ↔ 对话，
// 返回按钮回列表）。
//
// 数据复用：列表走 listClaudeSessions（与 /sessions 同一来源），行要素
// 复用 chatWorkspaceModel/formatRelative；会话详情只在选中时拉一次
// getClaudeSession——对话面板需要 running/ended 与来源（非远程会话没有
// 对话，主区给提示）。“新建远程会话”入口跳回 /sessions：完整的代理面板
// （在线状态、白名单、可续开列表）在那里，这里只保留轻量入口。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { getClaudeSession, listClaudeSessions } from '@/api/endpoints'
import type { SessionDetail, SessionSummary } from '@/api/schema'
import AppHeader from '@/components/AppHeader.vue'
import ChatSessionList from '@/components/ChatSessionList.vue'
import EmptyState from '@/components/EmptyState.vue'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { sessionDisplayName } from '@/components/chatWorkspaceModel'

// WIDE_QUERY 桌面双栏断点：≥900px 双栏，窄屏单栏两态。CHROME_QUERY 是
// 全局导航断点（≥1024px 出侧栏）：/chat 不在底部标签栏的页面清单里，
// 断点之下的列表态需要一个返回箭头，不然进得来出不去。
const WIDE_QUERY = '(min-width: 900px)'
const CHROME_QUERY = '(min-width: 1024px)'

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()

const sessionID = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))

type ListState = 'loading' | 'ready' | 'error'

const listState = ref<ListState>('loading')
const sessions = ref<SessionSummary[]>([])
// session 选中会话的详情：对话面板按它取 running/ended 与来源；404 表示
// 未知或不属于当前用户（api.md 第 2 节），普通失败给可重试错误态。
const session = ref<SessionDetail | null>(null)
const sessionMissing = ref(false)
const sessionLoadFailed = ref(false)

// isWide/hasChrome 由 matchMedia 驱动；matchMedia 不可用的环境（旧内核/
// 测试桩缺失）按窄屏收——单栏有返回按钮兜底，布局不塌。
const isWide = ref(false)
const hasChrome = ref(false)
let wideList: MediaQueryList | null = null
let chromeList: MediaQueryList | null = null

function onMediaChange(): void {
  if (wideList !== null) isWide.value = wideList.matches
  if (chromeList !== null) hasChrome.value = chromeList.matches
}

function onList(list: MediaQueryList): void {
  if (typeof list.addEventListener === 'function') list.addEventListener('change', onMediaChange)
  else if (typeof list.addListener === 'function') list.addListener(onMediaChange)
}

function offList(list: MediaQueryList): void {
  if (typeof list.removeEventListener === 'function') list.removeEventListener('change', onMediaChange)
  else if (typeof list.removeListener === 'function') list.removeListener(onMediaChange)
}

function watchMedia(): void {
  if (typeof window.matchMedia !== 'function') return
  wideList = window.matchMedia(WIDE_QUERY)
  chromeList = window.matchMedia(CHROME_QUERY)
  onMediaChange()
  onList(wideList)
  onList(chromeList)
}

function unwatchMedia(): void {
  if (wideList !== null) offList(wideList)
  if (chromeList !== null) offList(chromeList)
  wideList = null
  chromeList = null
}

// 双栏/两态的显示条件：桌面两栏都在；窄屏按是否选中会话二选一。
const showSide = computed(() => isWide.value || sessionID.value === '')
const showMain = computed(() => isWide.value || sessionID.value !== '')

// chatReady 远程会话才渲染对话面板（与会话详情页的页签显隐同一把关）。
const chatReady = computed(() => session.value !== null && session.value.source === 'agent' && !sessionMissing.value)

// mainTitle 主区标题：展示名（title 优先），未选会话时用列表页标题。
const mainTitle = computed(() => {
  const detail = session.value
  if (sessionID.value !== '' && detail !== null) return sessionDisplayName(detail)
  return t('sessions.title')
})

// loadList 拉会话列表：失败给可重试错误态（列表是工作台的另一半，不能
// 静默空着）。
async function loadList(): Promise<void> {
  listState.value = 'loading'
  try {
    sessions.value = await listClaudeSessions()
    listState.value = 'ready'
  } catch (err) {
    listState.value = 'error'
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// loadSession 拉选中会话的详情：切会话先回未加载态（旧详情不能串给新会话）。
async function loadSession(): Promise<void> {
  session.value = null
  sessionMissing.value = false
  sessionLoadFailed.value = false
  if (sessionID.value === '') return
  try {
    session.value = await getClaudeSession(sessionID.value)
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) {
      sessionMissing.value = true
      return
    }
    sessionLoadFailed.value = true
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// select 点行切换：同会话不重复导航；路由参数驱动，组件按 sessionID 响应。
function select(id: string): void {
  if (id === sessionID.value) return
  void router.push(`/chat/${id}`)
}

// goList 窄屏对话态返回列表；goSessions 去会话页签（完整代理面板所在）。
function goList(): void {
  void router.push('/chat')
}

function goSessions(): void {
  void router.push('/sessions')
}

onMounted(() => {
  watchMedia()
  void loadList()
  void loadSession()
})

onBeforeUnmount(() => {
  unwatchMedia()
})

// 路由参数变化（点行切换/返回列表）：重拉选中会话的详情；列表不重拉，
// 高亮由 currentID 派生。
watch(sessionID, () => {
  void loadSession()
})
</script>

<template>
  <div class="chat-workspace" data-testid="chat-workspace">
    <!-- 左栏：会话列表。桌面常驻；窄屏只在未选中会话（列表态）时显示。 -->
    <aside v-if="showSide" class="chat-workspace__side" data-testid="chat-side">
      <div class="chat-workspace__side-head">
        <!-- 全局导航不在场（<1024px）时给返回箭头：/chat 不在底部标签栏
             的页面清单里，列表态不能进得来出不去。 -->
        <button
          v-if="!hasChrome"
          type="button"
          class="chat-workspace__side-back"
          :aria-label="t('common.back')"
          data-testid="chat-side-back"
          @click="goSessions"
        >
          <van-icon name="arrow-left" />
        </button>
        <h1 class="chat-workspace__side-title">{{ t('sessions.title') }}</h1>
        <van-button size="small" plain round type="primary" data-testid="chat-new-session" @click="goSessions">
          {{ t('agentPanel.newSession') }}
        </van-button>
      </div>
      <van-loading v-if="listState === 'loading'" class="chat-workspace__list-loading" />
      <EmptyState v-else-if="listState === 'error'" compact :text="t('common.loadFailed')" data-testid="chat-list-error">
        <van-button size="small" round plain type="primary" data-testid="chat-list-retry" @click="loadList">
          {{ t('common.retry') }}
        </van-button>
      </EmptyState>
      <van-empty v-else-if="sessions.length === 0" :description="t('sessions.empty')" data-testid="chat-list-empty" />
      <div v-else class="chat-workspace__list-body">
        <ChatSessionList :sessions="sessions" :currentID="sessionID" @select="select" />
      </div>
    </aside>

    <!-- 主区：对话。桌面常驻（未选会话给选择提示）；窄屏只在选中（对话
         态）时显示，头部带返回按钮回列表。 -->
    <section v-if="showMain" class="chat-workspace__main" data-testid="chat-main">
      <AppHeader v-if="sessionID !== ''" :title="mainTitle" :back="!isWide" @back="goList" />
      <div class="chat-workspace__body">
        <van-empty v-if="sessionID === ''" :description="t('chatWorkspace.pickHint')" data-testid="chat-pick-empty" />
        <van-empty v-else-if="sessionMissing" :description="t('sessions.sessionMissing')" data-testid="chat-session-missing" />
        <EmptyState
          v-else-if="sessionLoadFailed && session === null"
          compact
          :text="t('common.loadFailed')"
          data-testid="chat-session-error"
        >
          <van-button size="small" round plain type="primary" data-testid="chat-session-retry" @click="loadSession">
            {{ t('common.retry') }}
          </van-button>
        </EmptyState>
        <van-loading v-else-if="session === null" class="chat-workspace__loading" vertical />
        <!-- 注意：prop 名带大写 I，绑定必须写 :sessionID（与详情页同一约定）。 -->
        <SessionChatPanel
          v-else-if="chatReady"
          :key="sessionID"
          class="chat-workspace__chat"
          full-height
          :sessionID="sessionID"
          :running="session?.state === 'running'"
          :ended="session?.state === 'ended'"
        />
        <!-- 非远程会话没有对话（spec 3.11：页签/工作台仅 source=agent）。 -->
        <EmptyState v-else compact :text="t('chatWorkspace.nonRemote')" data-testid="chat-non-remote" />
      </div>
    </section>
  </div>
</template>

<style lang="scss" scoped>
.chat-workspace {
  display: flex;
  height: 100vh;
  height: 100dvh;
  min-height: 0;
  background: var(--bg);

  // 左栏（约 280px）：列表列，桌面常驻、窄屏占满。
  &__side {
    flex: 0 0 280px;
    width: 280px;
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
    border-right: 1px solid var(--border);
    background: var(--surface);
  }

  &__side-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    padding: var(--sp-3) var(--sp-3);
    border-bottom: 1px solid var(--border);
  }

  // 返回箭头（AppHeader 同款圆形按钮）：窄屏/无侧栏断点下的列表态出口。
  &__side-back {
    display: flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    width: 34px;
    height: 34px;
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--ink-2);
    font-size: 18px;
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &:active {
      background: var(--accent-tint);
      color: var(--accent);
    }
  }

  &__side-title {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-15);
    font-weight: 600;
    color: var(--ink-1);
    margin: 0;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  &__list-loading {
    padding: var(--sp-6);
    text-align: center;
  }

  &__list-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: var(--sp-3);
  }

  // 主区：全高 flex 列——消息区吃掉剩余高度内部滚动（在 SessionChatPanel
  // 的 full 形态里），输入区贴底。
  &__main {
    flex: 1;
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  &__body {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    padding: var(--sp-3) var(--sp-4) 0;
  }

  &__loading {
    flex: 1;
    padding: var(--sp-6);
  }

  &__chat {
    flex: 1;
    min-height: 0;
  }

  // 窄屏单栏两态：列表与对话各占满整幅。
  @media (max-width: 899.98px) {
    &__side {
      flex: 1;
      width: 100%;
      border-right: none;
    }

    &__body {
      padding: var(--sp-2) var(--sp-3) 0;
    }
  }
}
</style>
