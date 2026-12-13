<script setup lang="ts">
// 会话列表页（system-design 第 7 节 /sessions，api.md 第 8 节）。票 17
// （spec 决策 26）起改为钻取式层级入口，替代“代理面板 + 可续开扁平列表
// + 分组列表”的三段堆叠（用户原话：卡片点开应该是文件夹，再点开才是会
// 话列表）：
//   L1 代理卡片（AgentProxyCard）：在线/离线、运行中数、白名单根数
//   L2 该代理的白名单根目录行：子树会话数（客户端计数）+ 行内新建入口
//   L3 该根子树的会话：可续开（AgentResumableList）+ 活跃代理会话
//      （ChatSessionList 按 cwd 子树过滤，分组照旧）
// 层级是页面内状态机（level/selectedProxyId/selectedRoot），不新增路由，
// 刷新后回到 L1（状态非持久，可接受）。hook 会话不进代理层级：留在 L1
// 之后的“本机会话”分组区（决策 19/22 路径）。代理接口 404/失败/没有任何
// 代理时整个钻取区隐藏（票 05 的降级模式随迁），页面回落到纯会话列表。
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { showConfirmDialog, showToast } from 'vant'
import { ApiError } from '@/api/client'
import {
  createAgentSession,
  listAgentDirs,
  listAgentProxies,
  listClaudeSessions,
  listResumableSessions,
  resumeAgentSession,
  stopAllAgentSessions,
} from '@/api/endpoints'
import type { AgentDir, AgentProxy, ResumableSession, SessionSummary } from '@/api/schema'
import {
  folderOptions,
  isForkResume,
  onlineAgents,
  pickFolder,
  proxyDisplayName,
  resumeTargetId,
} from '@/components/agentPanelModel'
import { agentSessionsInSubtree, groupLabel, isRemoteSession } from '@/components/chatWorkspaceModel'
import AgentNewSessionForm from '@/components/AgentNewSessionForm.vue'
import AgentProxyCard from '@/components/AgentProxyCard.vue'
import AgentResumableList from '@/components/AgentResumableList.vue'
import AppHeader from '@/components/AppHeader.vue'
import ChatSessionList from '@/components/ChatSessionList.vue'
import { commandAuth, proxySigningStateOf, UNSIGNED_STATE } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'
import { SIGN_ACTION_RESUME, SIGN_ACTION_START } from '@/security/signing'

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()

type PageState = 'loading' | 'ready' | 'error'
// DrillLevel 是钻取层级：L1 代理卡片 → L2 白名单根目录 → L3 会话列表。
type DrillLevel = 'proxies' | 'folders' | 'sessions'

const pageState = ref<PageState>('loading')
const sessions = ref<SessionSummary[]>([])

// proxies 为 null 表示代理接口不可用（404/失败），整个钻取区隐藏。
const proxies = ref<AgentProxy[] | null>(null)

// —— 钻取状态机（页面内 ref，不落路由）——
const level = ref<DrillLevel>('proxies')
// selectedProxyId 存 agent_id 而非对象：手动刷新替换整个代理数组后仍能
// 找回当前代理（掉线/消失则退回 L1，见 refreshDrilldown）。
const selectedProxyId = ref('')
const selectedRoot = ref('')

// 票 24：L3 所在助手的签名要求（未配对 + 要求 all → 横幅提示并禁用续开）。
const selectedSigning = ref<ProxySigningState>(UNSIGNED_STATE)

const drilldownVisible = computed(() => proxies.value !== null && proxies.value.length > 0)

// noAgents 代理接口可用但一条助手都没有（票 18，spec 决策 28“空态即引
// 导”）：不再静默回落成纯列表，给“先在电脑上启动远程助手”的引导与接入
// 码页入口；本机会话列表照常保留在下方。
const noAgents = computed(() => proxies.value !== null && proxies.value.length === 0)

// hasOnlineProxy L1 卡片下方提示行的开关：一张在线卡都没有才提示（票 18）。
const hasOnlineProxy = computed(() => (proxies.value ?? []).some((proxy) => proxy.online === true))

// selectedProxy 当前钻取代理的活对象：随 proxies 刷新收敛，找不到为
// undefined（此时层级会被 refreshDrilldown 重置，渲染层不会遇到）。
const selectedProxy = computed(() => (proxies.value ?? []).find((proxy) => proxy.agent_id === selectedProxyId.value))

// proxyName 面包屑与可续开行共用的代理名（display 回退 agent_id）。
const proxyName = computed(() => (selectedProxy.value === undefined ? '' : proxyDisplayName(selectedProxy.value)))

// crumb 面包屑：L2 显示代理名；L3 显示“代理名 / 根末段”。
const crumb = computed(() =>
  level.value === 'sessions' ? `${proxyName.value} / ${groupLabel(selectedRoot.value)}` : proxyName.value,
)

// rootRows L2 行视图：根目录路径 + 末段 + 该子树会话数（客户端计数：
// listClaudeSessions 按 cwd 子树过滤，票 15 的 pathInSubtree；只数代理托
// 管会话——L2/L3 是代理层级，hook 会话在本机会话区）。全部新对象。
const rootRows = computed(() => {
  if (selectedProxy.value === undefined) return []
  return folderOptions(selectedProxy.value).map((root) => ({
    root,
    label: groupLabel(root),
    count: agentSessionsInSubtree(sessions.value, root).length,
  }))
})

// activeSessions L3 下半：该根子树内的活跃代理会话（分组照旧，由
// ChatSessionList 分组）。
const activeSessions = computed(() => agentSessionsInSubtree(sessions.value, selectedRoot.value))

// localSessions 本机会话区（L1 钻取区之后）：hook 会话不进代理层级；代
// 理接口不可用时没有钻取区，列表回落为全量（无从归属就不强行拆分）。
const localSessions = computed(() =>
  drilldownVisible.value ? sessions.value.filter((session) => !isRemoteSession(session)) : sessions.value,
)

onMounted(() => {
  void loadProxies()
  void bootstrapSessions()
})

// 列表页一次拉满一页上限（服务端默认 20、最大 100）：L2 的子树计数与
// L3 的过滤都吃同一份数据，默认分页会把“N 个对话”数少。仍超过 100 条时
// 计数以本页数据为准（列表页不做翻页，与既有形态一致）。
const sessionsPageLimit = 100

// bootstrapSessions 首次进页拉会话列表：loading/error 状态机只在这条路径
// 上翻转，手动刷新走 silentPullSessions（不闪骨架屏）。
async function bootstrapSessions(): Promise<void> {
  pageState.value = 'loading'
  try {
    sessions.value = await listClaudeSessions({ limit: sessionsPageLimit })
    pageState.value = 'ready'
  } catch (err) {
    pageState.value = 'error'
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// silentPullSessions 手动刷新用的静默重拉：失败保留旧列表并 toast（页面
// 已有数据，不该闪错误空态）。
async function silentPullSessions(): Promise<void> {
  try {
    sessions.value = await listClaudeSessions({ limit: sessionsPageLimit })
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// loadProxies 拉代理列表：404/失败一律置 null（整个钻取区隐藏，WHY 见文
// 件头），错误不弹——增强入口不能挡住会话列表本身。
async function loadProxies(): Promise<void> {
  try {
    proxies.value = await listAgentProxies()
  } catch {
    proxies.value = null
  }
}

// refreshDrilldown L1 头部的手动刷新（在线状态暂不接实时事件）：代理、
// 会话列表都重拉；L3 下可续开也重拉。当前钻取代理掉线/消失时退回 L1
// （离线层级里的“新建/续开”都发不出去，留在里面只会反复碰壁）。
async function refreshDrilldown(): Promise<void> {
  await loadProxies()
  void silentPullSessions()
  if (selectedProxyId.value !== '') {
    selectedSigning.value = await proxySigningStateOf(selectedProxy.value)
    const live = (proxies.value ?? []).find((proxy) => proxy.agent_id === selectedProxyId.value)
    if (live === undefined || live.online !== true) {
      resetDrilldown()
      return
    }
    if (level.value === 'sessions') await loadResumable()
  }
}

// resetDrilldown 清空钻取状态回 L1：不可变式整组替换，不清单个字段。
function resetDrilldown(): void {
  level.value = 'proxies'
  selectedProxyId.value = ''
  selectedRoot.value = ''
  resumable.value = []
  selectedSigning.value = UNSIGNED_STATE
}

// openProxy 点在线卡进 L2；离线卡在卡片上已 disabled，这里再拦一道。
function openProxy(proxy: AgentProxy): void {
  if (proxy.online !== true) return
  selectedProxyId.value = proxy.agent_id
  selectedRoot.value = ''
  level.value = 'folders'
}

// openFolder 点根目录行进 L3：可续开按（代理, 根）拉取。
async function openFolder(root: string): Promise<void> {
  selectedRoot.value = root
  level.value = 'sessions'
  selectedSigning.value = await proxySigningStateOf(selectedProxy.value)
  await loadResumable()
}

// goBack 逐级返回：L3→L2（清根与可续开），L2→L1（清代理选择）。
function goBack(): void {
  if (level.value === 'sessions') {
    level.value = 'folders'
    selectedRoot.value = ''
    resumable.value = []
    return
  }
  if (level.value === 'folders') {
    level.value = 'proxies'
    selectedProxyId.value = ''
  }
}

// loadResumable 按（当前代理, 所选根）拉可续开列表；选择不完整时不打接口。
async function loadResumable(): Promise<void> {
  if (selectedProxy.value === undefined || selectedRoot.value === '') {
    resumable.value = []
    return
  }
  try {
    resumable.value = await listResumableSessions(selectedProxy.value.agent_id, selectedRoot.value)
  } catch (err) {
    // 失败不能冒充“没有可续开”，弹服务端消息让用户可重试（重新进 L3）。
    resumable.value = []
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// —— 新建远程会话（L2/L3 入口预填代理与根，弹层表单仍可改）——
const formVisible = ref(false)
const formAgentId = ref('')
const formFolder = ref('')
// 子目录两级选择（票 12，spec 决策 17）：formSubdir 是所选子目录完整路径，
// 空串表示“根目录本身”。
const formSubdir = ref('')
const subdirs = ref<AgentDir[]>([])
const messageText = ref('')
const creating = ref(false)

// online 新建表单的可选代理：仅在线（契约）；离线行只展示状态。
const online = computed(() => onlineAgents(proxies.value ?? []))

// formAgent 弹层表单当前选中的在线代理。
const formAgent = computed(() => online.value.find((proxy) => proxy.agent_id === formAgentId.value))

// effectiveFolder 创建实际用的目录（票 12）：选了子目录是子目录完整路径，
// 否则是根目录本身。
const effectiveFolder = computed(() => (formSubdir.value !== '' ? formSubdir.value : formFolder.value))

// 票 24：表单所在助手的签名要求（未配对 + 要求 all → 禁止开始）。
const formSigning = ref<ProxySigningState>(UNSIGNED_STATE)
watch(
  () => formAgent.value,
  (agent) => {
    void proxySigningStateOf(agent).then((state) => (formSigning.value = state))
  },
)

// canCreate 三个前置齐了才能提交：在线代理、白名单目录、非空白首条消息
// （票 24 增补：助手要求签名而本机未配对时禁用）。
const canCreate = computed(
  () =>
    formAgent.value !== undefined &&
    formFolder.value !== '' &&
    messageText.value.trim() !== '' &&
    !formSigning.value.blocked,
)

// openNewSession 从 L2 行/L3 头部进弹层：代理与根按所在层级预填（仍可改）。
function openNewSession(agentId: string, folder: string): void {
  formAgentId.value = agentId
  formFolder.value = folder
  formSubdir.value = ''
  messageText.value = ''
  formVisible.value = true
}

// loadSubdirs 按当前根拉直属子目录（票 12，GET /agent/dirs）：弹层打开且
// 选定了根才拉。失败降级为空列表——根目录本身仍可选可创建；错误 toast。
async function loadSubdirs(): Promise<void> {
  const agentId = formAgentId.value
  const root = formFolder.value
  if (!formVisible.value || agentId === '' || root === '') {
    subdirs.value = []
    return
  }
  try {
    const rows = await listAgentDirs(agentId, root)
    // 竞态防御：等待期间代理/根已换，旧响应丢弃。
    if (formAgentId.value !== agentId || formFolder.value !== root) return
    subdirs.value = rows
    if (formSubdir.value !== '' && !rows.some((dir) => dir.path === formSubdir.value)) {
      formSubdir.value = ''
    }
  } catch (err) {
    if (formAgentId.value !== agentId || formFolder.value !== root) return
    subdirs.value = []
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// 弹层打开、换代理或换根目录时重拉子目录（单点触发：loadSubdirs 自己对
// 弹层收起/选择不全的情形空转）。
watch(
  () => [formVisible.value, formAgentId.value, formFolder.value] as const,
  () => {
    void loadSubdirs()
  },
)

// onFormAgentChange 换代理：目录按白名单保留/回退，子目录选择失效。
function onFormAgentChange(agentId: string): void {
  formAgentId.value = agentId
  formFolder.value = pickFolder(formAgent.value, formFolder.value)
  formSubdir.value = ''
}

// onFormFolderChange 换根目录：子目录回“根目录本身”，选项由 watch 重拉。
function onFormFolderChange(folder: string): void {
  formFolder.value = folder
  formSubdir.value = ''
}

// create 开新会话：服务端经代理通道下发 session.start（cwd 在白名单子树
// 内由两侧同一判定校验）；成功收起弹层并跳新会话的对话工作台，失败 toast
// 服务端消息（409 代理离线 / 白名单不符等契约错误都带可读 message）。
async function create(): Promise<void> {
  if (!canCreate.value || creating.value) return
  creating.value = true
  try {
    const text = messageText.value.trim()
    const auth = await commandAuth(formSigning.value, SIGN_ACTION_START, { cwd: effectiveFolder.value, text })
    const created = await createAgentSession({
      agent_id: formAgentId.value,
      folder: effectiveFolder.value,
      text,
      auth,
    })
    formVisible.value = false
    router.push(`/chat/${resumeTargetId(created.claude_session_id, '')}`)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('agentPanel.createFailed'))
  } finally {
    creating.value = false
  }
}

// resume 续开（L3 上半）：主按钮=分叉档（fork 按 interactive 判定，
// ADR-0014），跳返回会话（分叉后是新 ID）的对话工作台；进行中的一次续开
// 锁住其它按钮。folder 带上条目归属目录（票 19）：源对话没有 Hermes 行时
// 服务端用它补 cwd——可续开列表里的终端对话必须真的能续。
const resumable = ref<ResumableSession[]>([])
const resumingId = ref('')

async function resume(item: ResumableSession): Promise<void> {
  if (resumingId.value !== '' || selectedProxy.value === undefined) return
  const signing = await proxySigningStateOf(selectedProxy.value)
  if (signing.blocked) {
    showToast(t(signing.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing'))
    return
  }
  const folder = item.folder ?? ''
  const fork = isForkResume(item)
  resumingId.value = item.session_id
  try {
    // 票 24：签名载荷与服务器将下发的帧同形（cwd/fork/session_id）。
    const auth = await commandAuth(signing, SIGN_ACTION_RESUME, { cwd: folder, fork, session_id: item.session_id })
    const created = await resumeAgentSession({
      agent_id: selectedProxy.value.agent_id,
      session_id: item.session_id,
      fork,
      folder,
      auth,
    })
    router.push(`/chat/${resumeTargetId(created.claude_session_id, item.session_id)}`)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('agentPanel.resumeFailed'))
  } finally {
    resumingId.value = ''
  }
}

// takeover 接管原对话（票 19 方案 C，spec 决策 31）：次级动作，确认弹窗
// 醒目写明并发写风险，确认后才以 mode=takeover 调用（服务端下发原地
// --resume，单线历史）。取消即返回，不发请求。
async function takeover(item: ResumableSession): Promise<void> {
  if (resumingId.value !== '' || selectedProxy.value === undefined) return
  try {
    await showConfirmDialog({
      title: t('agentPanel.takeoverTitle'),
      message: t('agentPanel.takeoverWarn'),
      confirmButtonText: t('agentPanel.takeoverConfirm'),
      cancelButtonText: t('common.cancel'),
    })
  } catch {
    return // 用户取消：弹窗 reject，什么都不做
  }
  const signing = await proxySigningStateOf(selectedProxy.value)
  if (signing.blocked) {
    showToast(t(signing.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing'))
    return
  }
  const folder = item.folder ?? ''
  resumingId.value = item.session_id
  try {
    const auth = await commandAuth(signing, SIGN_ACTION_RESUME, { cwd: folder, fork: false, session_id: item.session_id })
    const created = await resumeAgentSession({
      agent_id: selectedProxy.value.agent_id,
      session_id: item.session_id,
      folder,
      mode: 'takeover',
      auth,
    })
    router.push(`/chat/${resumeTargetId(created.claude_session_id, item.session_id)}`)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('agentPanel.resumeFailed'))
  } finally {
    resumingId.value = ''
  }
}

// openSession L3 会话行进详情：/sessions 页的行入口保持进会话详情（决策
// 22 的“进对话统一去工作台”指对话入口，列表行的详情页仍承载收件箱/指令
// 队列/时间线）。
function openSession(id: string): void {
  void router.push(`/sessions/${id}`)
}

// goAccess 空态引导的出口：接入码页（远程助手与 hook 上报都靠接入码连上
// Hermes，指向那里是“下一步去哪”的可执行答案）。
function goAccess(): void {
  void router.push('/tokens')
}

// stopAll 停止全部远程对话（票 23）：L1 头部的一次性动作——确认弹窗写明
// 影响范围，确认后调服务端批量停止；完成按条数提示并刷新会话列表。取消
// 即返回，不发请求。
const stoppingAll = ref(false)

async function stopAll(): Promise<void> {
  if (stoppingAll.value) return
  try {
    await showConfirmDialog({
      title: t('agentPanel.stopAllTitle'),
      message: t('agentPanel.stopAllWarn'),
      confirmButtonText: t('agentPanel.stopAllConfirm'),
      cancelButtonText: t('common.cancel'),
    })
  } catch {
    return // 用户取消：弹窗 reject，什么都不做
  }
  stoppingAll.value = true
  try {
    const res = await stopAllAgentSessions()
    showToast(t('agentPanel.stopAllDone', { n: res.stopped }))
    void silentPullSessions()
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  } finally {
    stoppingAll.value = false
  }
}
</script>

<template>
  <div class="sessions-page">
    <AppHeader :title="t('sessions.title')" />
    <!-- 钻取区（票 17）：代理接口不可用（旧服务端 404/失败）时整块隐藏
         （降级模式随迁），不参与下面的 loading/error 状态机——面板拉不到
         不该拖垮会话列表；接口可用但一条助手都没有时走票 18 的空态引导。 -->
    <section v-if="drilldownVisible" class="sessions-drilldown" data-testid="agent-panel">
      <!-- 顶部返回导航 + 面包屑（L2=助手名；L3=助手名 / 文件夹末段）；
           L3 的新建入口同排右侧（预填助手与文件夹），刷新在每层都够得着。 -->
      <div v-if="level !== 'proxies'" class="sessions-drilldown__crumbs">
        <button type="button" class="sessions-drilldown__back" data-testid="sessions-back" @click="goBack">
          <van-icon name="arrow-left" />
          <span>{{ t('sessions.back') }}</span>
        </button>
        <span class="sessions-drilldown__crumb" data-testid="sessions-crumb">{{ crumb }}</span>
        <van-button
          v-if="level === 'sessions'"
          size="small"
          plain
          type="primary"
          class="sessions-drilldown__new"
          data-testid="agent-new-session"
          @click="openNewSession(selectedProxyId, selectedRoot)"
        >{{ t('agentPanel.newSession') }}</van-button>
        <van-button size="small" plain data-testid="agent-refresh" @click="refreshDrilldown">
          {{ t('common.refresh') }}
        </van-button>
      </div>

      <!-- L1：代理卡片（离线卡禁用）+ 手动刷新；一张在线卡都没有时补一行
           “先在电脑上启动”的提示（票 18，spec 决策 28）。 -->
      <template v-if="level === 'proxies'">
        <header class="sessions-drilldown__head">
          <h2 class="sessions-drilldown__title">{{ t('agentPanel.title') }}</h2>
          <div class="sessions-drilldown__actions">
            <van-button
              size="small"
              plain
              type="danger"
              class="sessions-drilldown__stopall"
              data-testid="agent-stop-all"
              :disabled="stoppingAll"
              @click="stopAll"
            >{{ t('agentPanel.stopAll') }}</van-button>
            <van-button size="small" plain class="sessions-drilldown__refresh" data-testid="agent-refresh" @click="refreshDrilldown">
              {{ t('common.refresh') }}
            </van-button>
          </div>
        </header>
        <div class="sessions-drilldown__cards">
          <AgentProxyCard v-for="proxy in proxies" :key="proxy.agent_id" :proxy="proxy" @open="openProxy(proxy)" />
        </div>
        <p v-if="!hasOnlineProxy" class="sessions-drilldown__offline-hint" data-testid="agent-offline-hint">
          {{ t('agentPanel.offlineHint') }}
        </p>
      </template>

      <!-- L2：允许的文件夹行（末段加粗 + title 全路径 + 子树对话数），
           行内新建对话（助手/文件夹已选），点行进 L3（动词化说明“查看对
           话”，完整描述在 aria-label）。 -->
      <template v-else-if="level === 'folders'">
        <p v-if="rootRows.length === 0" class="sessions-drilldown__empty" data-testid="folders-empty">
          {{ t('agentPanel.noFolders') }}
        </p>
        <div v-else class="sessions-drilldown__folders">
          <div
            v-for="row in rootRows"
            :key="row.root"
            class="sessions-drilldown__folder"
            role="button"
            tabindex="0"
            data-testid="folder-row"
            :aria-label="t('sessions.viewFolderHint')"
            @click="openFolder(row.root)"
            @keydown.enter="openFolder(row.root)"
          >
            <span class="sessions-drilldown__folder-main">
              <span class="sessions-drilldown__folder-name" data-testid="folder-row-name" :title="row.root">{{ row.label }}</span>
              <span class="sessions-drilldown__folder-count tabular" data-testid="folder-row-count">
                {{ t('sessions.subtreeCount', { n: row.count }) }}
              </span>
            </span>
            <span class="sessions-drilldown__folder-open">{{ t('sessions.viewFolder') }}</span>
            <van-button
              size="small"
              plain
              type="primary"
              data-testid="agent-new-session"
              @click.stop="openNewSession(selectedProxyId, row.root)"
            >{{ t('agentPanel.newSession') }}</van-button>
          </div>
        </div>
      </template>

      <!-- L3：该根子树的会话——上半可续开（行内标代理名），一句覆盖范
           围说明，下半活跃代理会话（分组照旧，行语义随迁）。 -->
      <template v-else>
        <p class="sessions-drilldown__note" data-testid="sessions-subtree-note">{{ t('sessions.subtreeNote') }}</p>
        <p v-if="selectedSigning.blocked" class="sessions-drilldown__blocked" data-testid="sessions-signing-blocked">
          {{ t(selectedSigning.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing') }}
        </p>
        <AgentResumableList
          :items="resumable"
          :resuming="resumingId !== ''"
          :agent-name="proxyName"
          @resume="resume"
          @takeover="takeover"
        />
        <h3 class="sessions-drilldown__active" data-testid="sessions-active-title">{{ t('sessions.activeSessions') }}</h3>
        <ChatSessionList v-if="activeSessions.length > 0" :sessions="activeSessions" :currentID="''" @select="openSession" />
        <p v-else class="sessions-drilldown__none">{{ t('sessions.empty') }}</p>
      </template>
    </section>

    <van-skeleton v-if="pageState === 'loading'" class="sessions-page__skeleton" title :row="2" :loading="true" />
    <van-skeleton v-if="pageState === 'loading'" class="sessions-page__skeleton" title :row="2" :loading="true" />
    <van-empty v-else-if="pageState === 'error'" :description="t('common.loadFailed')">
      <van-button size="small" plain type="primary" @click="bootstrapSessions">{{ t('common.retry') }}</van-button>
    </van-empty>
    <!-- 本机对话区（票 17）：hook 会话的分组列表放在钻取区之后，只在 L1
         层级可见（钻进助手层级时本区与回落列表都隐藏，不混进代理层级）；
         无助手时（票 18 引导态）同样展示，列表即全量会话。引导块与列表同
         支渲染（一个 v-else-if 分支），v-if/v-else-if 链不能被拆开。 -->
    <template v-else-if="level === 'proxies' && (drilldownVisible || noAgents)">
      <!-- 空态即引导（票 18，spec 决策 28）：代理接口可用但一条助手都没
           有时，给“先在电脑上启动远程助手”的引导 + 接入码页入口。 -->
      <section v-if="noAgents" class="sessions-drilldown__guide" data-testid="agent-guide">
        <van-empty :description="t('agentPanel.noAgentGuide')">
          <van-button size="small" round plain type="primary" data-testid="agent-guide-access" @click="goAccess">
            {{ t('agentPanel.goAccess') }}
          </van-button>
        </van-empty>
      </section>
      <section class="sessions-page__local" data-testid="sessions-local">
        <h3 class="sessions-page__local-title" data-testid="sessions-local-title">{{ t('sessions.localSessions') }}</h3>
        <div v-if="localSessions.length > 0" class="sessions-page__list" data-testid="sessions-list">
          <ChatSessionList :sessions="localSessions" :currentID="''" @select="openSession" />
        </div>
        <p v-else class="sessions-page__none">{{ t('sessions.empty') }}</p>
      </section>
    </template>
    <van-empty
      v-else-if="!drilldownVisible && sessions.length === 0"
      data-testid="sessions-empty"
      :description="t('sessions.empty')"
    />
    <!-- 无代理接口（旧服务端）时的回落列表：全量会话按文件夹分组，与
         工作台同组件同形态（票 16 形态保留）。 -->
    <div v-else-if="!drilldownVisible" class="sessions-page__list" data-testid="sessions-list">
      <ChatSessionList :sessions="sessions" :currentID="''" @select="openSession" />
    </div>

    <!-- 新建远程会话弹层（L2 行内 / L3 头部入口）：代理与根已预填，表单
         仍可改（下拉、子目录、首条消息）。 -->
    <van-popup :show="formVisible" position="bottom" round>
      <div v-if="formVisible" class="sessions-drilldown__form">
        <p v-if="formSigning.blocked" class="sessions-drilldown__blocked" data-testid="form-signing-blocked">
          {{ t(formSigning.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing') }}
        </p>
        <AgentNewSessionForm
          :agents="online"
          :folders="folderOptions(formAgent)"
          :agent-id="formAgentId"
          :folder="formFolder"
          :subdirs="subdirs"
          :subdir="formSubdir"
          :text="messageText"
          :can-create="canCreate"
          :creating="creating"
          @update:agent-id="onFormAgentChange"
          @update:folder="onFormFolderChange"
          @update:subdir="formSubdir = $event"
          @update:text="messageText = $event"
          @submit="create"
          @cancel="formVisible = false"
        />
      </div>
    </van-popup>
  </div>
</template>

<style lang="scss" scoped>
.sessions-page {
  padding-bottom: calc(60px + var(--sp-4));

  &__skeleton {
    margin: var(--sp-4);
    padding: var(--sp-3);
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
  }

  &__local {
    padding: var(--sp-3) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
  }

  &__local-title {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    margin: 0 0 var(--sp-2);
  }

  &__list {
    padding: var(--sp-3) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
  }

  &__none {
    font-size: var(--fs-12);
    color: var(--ink-4);
    margin: 0;
  }
}

// 钻取区（票 17）：与旧代理面板同一容器语言（页边距 + 单列 maxWidth）。
.sessions-drilldown {
  padding: var(--sp-3) var(--sp-4) 0;
  max-width: var(--col-max);
  margin: 0 auto;
  width: 100%;

  &__head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    margin-bottom: var(--sp-2);
  }

  &__title {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    margin: 0;
  }

  // 头部动作组（票 23）：停止全部（危险动作）与刷新并排。
  &__actions {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }

  &__cards {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }

  // L1 的“助手都不在线”提示行（票 18）：弱化一行，跟在卡片后面。
  &__offline-hint {
    font-size: var(--fs-12);
    color: var(--ink-4);
    margin: var(--sp-2) 0 0;
  }

  // 无助手空态引导（票 18）：van-empty 的说明文字默认居中偏淡，这里只
  // 收紧容器边距，插画与按钮沿用 Vant 默认形态。
  &__guide {
    padding: var(--sp-4) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
  }

  // 返回导航 + 面包屑：弱化的一行，不与卡片/列表抢视觉。
  &__crumbs {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin-bottom: var(--sp-2);
    min-width: 0;
  }

  &__back {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    flex-shrink: 0;
    border: none;
    background: transparent;
    padding: 2px 4px;
    font-size: var(--fs-13);
    color: var(--ink-3);
    cursor: pointer;
    transition: color var(--dur) var(--ease);

    &:hover {
      color: var(--ink-1);
    }
  }

  &__crumb {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-13);
    font-weight: 600;
    color: var(--ink-2);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__new {
    flex-shrink: 0;
  }

  // L2 根目录行：整行可点进 L3，行内新建按钮 stop 阻断冒泡。
  &__folders {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }

  &__folder {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--sp-2) var(--sp-3);
    box-shadow: var(--shadow-xs);
    cursor: pointer;
    transition: border-color var(--dur) var(--ease);

    &:hover {
      border-color: var(--accent);
    }
  }

  &__folder-main {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
  }

  &__folder-name {
    flex: 1;
    min-width: 0;
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__folder-count {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    background: var(--surface-2);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }

  // “查看对话”动词化提示（票 18 白话方向）：弱化文本，点行同义。
  &__folder-open {
    flex-shrink: 0;
    font-size: var(--fs-12);
    color: var(--ink-4);
  }

  // L3 说明文案（用户追问）：覆盖范围与白名单边界一句话。
  &__note {
    font-size: var(--fs-12);
    color: var(--ink-4);
    background: var(--surface-2);
    border-radius: var(--radius-sm);
    padding: var(--sp-1) var(--sp-2);
    margin: 0 0 var(--sp-2);
  }

  &__active {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    margin: var(--sp-3) 0 var(--sp-2);
  }

  &__blocked {
    margin: 0 0 var(--sp-2);
    padding: var(--sp-1) var(--sp-2);
    border-radius: var(--radius-sm);
    background: var(--warning-tint);
    color: var(--warning);
    font-size: var(--fs-12);
  }

  &__empty {
    font-size: var(--fs-12);
    color: var(--ink-4);
    margin: 0;
  }

  &__none {
    font-size: var(--fs-12);
    color: var(--ink-4);
    margin: 0;
  }

  // 弹层内边距：底部抽屉里的表单卡片。
  &__form {
    padding: var(--sp-3) var(--sp-4) calc(var(--sp-4) + 12px);
  }
}
</style>
