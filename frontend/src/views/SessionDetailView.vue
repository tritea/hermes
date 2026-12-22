<script setup lang="ts">
// 会话详情（api.md 第 8 节，票 14/05/15）：会话摘要、收件箱页签（本会话
// 的待处理与提醒，票 05）、指令队列（列表、提交、撤销排队中的指令）与事
// 件时间线（只含元数据：事件名、处理结果、HTTP 状态、延迟与请求 ID，
// 不含载荷内容）。票 15 起对话只存在于工作台：页签不再有“对话”，头部
// “打开对话”统一跳 /chat/{id}（所有来源的会话都有对话工作台）。票 70 起
// 指令队列的提交表单改走插话（useHoldInterject），只在本机行可留话时
// 出现，送达时机固定下一轮结束（不再有下次提交提示词的勾选）。
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast, showConfirmDialog, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { cancelInstruction, getClaudeSession, getSettings, listInstructions, listSessionEvents } from '@/api/endpoints'
import type { Instruction, SessionDetail, SessionEvent } from '@/api/schema'
import { formatDate } from '@/utils/format'
import AppHeader from '@/components/AppHeader.vue'
import { conversationDisplayName } from '@/components/conversationName'
import SessionChip from '@/components/SessionChip.vue'
import SessionInboxPanel from '@/components/SessionInboxPanel.vue'
import { useNoticesStore } from '@/stores/notices'
import { useRealtimeStore } from '@/stores/realtime'
import { useRequestsStore } from '@/stores/requests'
import { useHoldInterject } from '@/notices/useHoldInterject'

const BODY_MAX = 9000

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()

const sessionID = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))
const session = ref<SessionDetail | null>(null)
// chatTargetID 打开对话的落点（票 68）：详情 conversation 块的规范行 ID；
// 旧服务端缺块/无值回退当前行 ID。
const chatTargetID = computed(() => {
  const canonical = session.value?.conversation?.id ?? ''
  return canonical !== '' ? canonical : sessionID.value
})
const instructions = ref<Instruction[]>([])
const events = ref<SessionEvent[]>([])
const eventsLoaded = ref(false)
const loadFailed = ref(false)
// sessionMissing 404：未知或不属于当前用户（api.md 第 2 节）。
const sessionMissing = ref(false)

// 留话组合式函数（票 70；审查修复 3）：页面 refresh() 已经拿到带 interject
// 块的 session，传进去，这里不再重复请求详情；available 为真才出表单。
const {
  available: holdAvailable,
  localSessionID: holdLocalSessionID,
  noteKey: holdNoteKey,
  disabled: holdDisabled,
  sending: holdSending,
  send: holdSend,
} = useHoldInterject({
  sessionID: () => sessionID.value,
  detail: () => session.value,
  t,
  toast: showToast,
})

// instructionListID 拉取/重拉指令队列用的行 ID：有本机行就用本机行，只读
// 跟随行页面发送前后、撤销后都用同一行取数（票 70 审查修复 5）。
const instructionListID = computed(() => holdLocalSessionID.value || sessionID.value)

// instructionIsProxyRow 真正的代理行（由网页在跑，不可留话）：不是只读
// 跟随行，也不是 hook 本机行。没装 hook / 加载中 / 加载失败由说明键区分。
const instructionIsProxyRow = computed<boolean>(() => {
  const row = session.value
  if (row === null) return false
  return row.source === 'agent' && row.view_only !== true
})

const realtime = useRealtimeStore()
// 收件箱页签（票 05）的数据源：全局 store，由长轮询喂，本页按会话 ID 过滤。
const requests = useRequestsStore()
const notices = useNoticesStore()

const body = ref('')
const bodyTooLong = computed(() => body.value.length > BODY_MAX)
// refreshing 留话成功后的队列刷新在途：与 holdSending 一起让提交键保持
// loading；发送本身的失败由 useHoldInterject toast。
const refreshing = ref(false)
// 指令模板（票 P2-04）：读取失败按空列表处理，不影响手写指令。
const instructionTemplates = ref<string[]>([])

function fillInstruction(text: string): void {
  body.value = text
}

function instructionStatusLabel(status: string): string {
  const keys: Record<string, string> = {
    queued: 'sessions.statusQueued',
    delivered: 'sessions.statusDelivered',
    expired: 'sessions.statusExpired',
    cancelled: 'sessions.statusCancelled',
  }
  const key = keys[status]
  return key === undefined ? status : t(key)
}

// deliverPlanLabel 描述排队指令的送达时机：两种都选时写"任一断点"。
function deliverPlanLabel(item: Instruction): string {
  if (item.on_stop && item.on_prompt) return t('sessions.deliverAny')
  if (item.on_stop) return t('sessions.deliverStop')
  return t('sessions.deliverPrompt')
}

// outcomeLabel 入口记录的处理结果（system-design 1.2 的封闭词汇）。
function outcomeLabel(outcome: string): string {
  const keys: Record<string, string> = {
    held: 'sessions.outcomeHeld',
    passed: 'sessions.outcomePassed',
    rejected: 'sessions.outcomeRejected',
    unhandled: 'sessions.outcomeUnhandled',
    shed: 'sessions.outcomeShed',
    failed: 'sessions.outcomeFailed',
    received: 'sessions.outcomeReceived',
  }
  const key = keys[outcome]
  return key === undefined ? outcome : t(key)
}

function stateLabel(detail: SessionDetail): string {
  const keys: Record<string, string> = {
    running: 'sessions.stateRunning',
    waiting: 'sessions.stateWaiting',
    idle: 'sessions.stateIdle',
    ended: 'sessions.stateEnded',
  }
  const key = keys[detail.state ?? '']
  return key === undefined ? (detail.state ?? '') : t(key)
}

// identityName 会话展示名（spec 4.1；票 72 统一名字规则）：显式标题 →
// 详情 conversation 块的 last_prompt（最近一条用户提问）→ 后端拼好的
// display_name（标题优先、否则项目名）→ 项目名。与侧栏、页头同一份规则。
const identityName = computed(() => {
  const row = session.value
  if (row === null) return ''
  const fallback = row.display_name !== '' ? row.display_name : (row.project_name ?? '')
  return conversationDisplayName({
    title: row.title,
    lastPrompt: row.conversation?.last_prompt ?? '',
    fallback,
  })
})

// showIdentity 摘要卡的短标识行：名字与短标识都没有就不渲染，避免
// SessionChip 降级成“会话已清理”误导（会话详情本身存在，行就在）。
const showIdentity = computed(() => {
  const row = session.value
  return row !== null && (identityName.value !== '' || row.short_key !== '')
})

// ensureInboxStores（票 05）：收件箱页签的数据来自全局 requests/notices
// store，挂载时补齐加载。requests 只在没拉过时全量拉一次；notices.load
// 自带“已加载则跳过”，两个入口都不会重复打接口——收件箱页已加载时这里
// 直接复用内存数据，之后随长轮询实时更新。
function ensureInboxStores(): void {
  if (!requests.loadedOnce && !requests.loading) void requests.refreshPending().catch(() => undefined)
  void notices.load().catch(() => undefined)
}

onMounted(() => {
  seenSeq = realtime.lastSeq
  refresh().catch(() => undefined)
  ensureInboxStores()
  getSettings()
    .then((row) => {
      instructionTemplates.value = row.instruction_templates
    })
    .catch(() => undefined)
})

async function refresh(): Promise<void> {
  loadFailed.value = false
  if (sessionID.value === '') return
  try {
    const detail = await getClaudeSession(sessionID.value)
    session.value = detail
    // 指令队列按本机行取数（与发送后、撤销后同一行）；详情里的 interject
    // 块先写入 session，holdLocalSessionID 随即更新。
    instructions.value = await listInstructions(instructionListID.value)
    // ?tab=chat 深链落点是对话工作台（remote-agent 票 08 的 /chat/:id，
    // 独立视图 + 左侧列表可切换）。票 15 起对所有来源的会话生效（工作台
    // 已去 source 门）。replace 掉带参中间态，返回键不会落回 detail?tab=
    // chat 再弹一次。
    if (route.query.tab === 'chat') {
      void router.replace(`/chat/${chatTargetID.value}`)
      return
    }
  } catch (err) {
    loadFailed.value = true
    if (err instanceof ApiError && err.status === 404) {
      sessionMissing.value = true
      return
    }
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// openChat 打开对话（票 15，spec 决策 22）：聊天只存在于工作台，这里保
// 留一个明确入口——所有来源的会话都跳 /chat/{id}（hook 会话在工作台里
// 是过程痕迹 + 分叉续开卡）。
function openChat(): void {
  void router.push(`/chat/${chatTargetID.value}`)
}

// 初始页签（票 05）：默认收件箱（票 15 起没有对话页签可落，?tab=chat 的
// 深链在 refresh 里直接 replace 去工作台）。
const activeTab = ref('inbox')

// switchTab 每次进入时间线 tab 都重新拉取：挂起中的 Stop 在入口记录落库
// 后才会出现，回来切 tab 时不能拿旧列表。
async function switchTab(name: string | number): Promise<void> {
  if (name === 'timeline') await loadEvents()
}

// eventTouchesSession 判断实时事件是否属于当前会话：提醒载荷带
// session_id，请求载荷带 session.id，其余（指令）不在这里处理。
function eventTouchesSession(ev: { payload: unknown }): boolean {
  if (ev.payload === null || typeof ev.payload !== 'object') return false
  const payload = ev.payload as Record<string, unknown>
  if (payload.session_id === sessionID.value) return true
  const session = payload.session as { id?: unknown } | undefined
  return session?.id === sessionID.value
}

// 会话相关的实时事件到达时重拉时间线：Stop 的入口记录在请求开始时
// 就先落库，但收件箱的提醒事件是另一个来源，这里以它为准触发刷新。
// 一次长轮询可能带回多条事件，按 seq 检查新增的那一批而不是只看最后一条。
let seenSeq = 0
watch(
  () => realtime.lastSeq,
  () => {
    const fresh = realtime.events.filter((ev) => typeof ev.seq === 'number' && ev.seq > seenSeq)
    seenSeq = realtime.lastSeq
    if (fresh.some(eventTouchesSession)) {
      loadEvents().catch(() => undefined)
    }
  },
)

// loadEvents 拉取事件时间线（只含元数据）。
async function loadEvents(): Promise<void> {
  if (sessionID.value === '') return
  try {
    events.value = await listSessionEvents(sessionID.value, 1, 20)
    eventsLoaded.value = true
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// send 提交指令：正文校验后交给 useHoldInterject（插话接口，固定“下一轮
// 结束”送达）；成功清空草稿、提示已发送，再按同一行 ID 刷新指令队列（不再
// 重复请求详情，票 70 审查修复 3）。禁用/加载失败时的提示由 holdSend 给。
async function send(): Promise<void> {
  if (holdSending.value || refreshing.value) return
  const text = body.value.trim()
  if (text === '' || text.length > BODY_MAX) {
    showToast(t('sessions.instructionRule'))
    return
  }
  const ok = await holdSend(text)
  if (!ok) return
  body.value = ''
  showSuccessToast(t('sessions.sendInstruction'))
  refreshing.value = true
  try {
    instructions.value = await listInstructions(instructionListID.value)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('sessions.sendFailed'))
  } finally {
    refreshing.value = false
  }
}

async function cancel(item: Instruction): Promise<void> {
  try {
    await showConfirmDialog({
      title: t('sessions.cancelInstruction'),
      message: t('sessions.cancelConfirm'),
      confirmButtonText: t('common.confirm'),
      cancelButtonText: t('common.cancel'),
    })
  } catch {
    return // 用户取消
  }
  try {
    await cancelInstruction(item.id)
    instructions.value = await listInstructions(instructionListID.value)
    session.value = await getClaudeSession(sessionID.value)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('sessions.cancelFailed'))
  }
}

function goBack(): void {
  // 票 45：会话列表就是聊天页 /chat（/sessions 只剩重定向，这里直接去
  // 真正的列表，不绕一跳）。
  router.push('/chat')
}
</script>

<template>
  <div class="session-detail">
    <!-- “打开对话”（票 15，spec 决策 22）：所有进对话的入口统一指向工作
         台；会话详情存在时才给（404 空态没有可去的会话）。 -->
    <AppHeader :title="t('sessions.detailTitle')" back @back="goBack">
      <template #actions>
        <van-button
          v-if="session !== null"
          size="small"
          plain
          round
          type="primary"
          data-testid="session-open-chat"
          @click="openChat"
        >
          {{ t('sessions.openChat') }}
        </van-button>
      </template>
    </AppHeader>

    <van-loading v-if="loadFailed && !sessionMissing && session === null" class="session-detail__loading" vertical />

    <van-empty v-if="sessionMissing" :description="t('sessions.sessionMissing')" data-testid="session-missing" />
    <template v-else-if="session !== null && !sessionMissing">
      <div class="session-detail__content">
        <!-- 桌面端两栏：左列会话摘要（吸顶），右列收件箱/指令队列/时间线；窄宽度堆叠 -->
        <div class="session-detail__panes">
          <aside class="session-detail__aside">
            <van-cell-group inset class="session-detail__meta">
              <van-cell :title="t('sessions.detailTitle')" :value="stateLabel(session)" data-testid="session-state" />
              <van-cell v-if="session.title !== undefined && session.title !== ''" :title="t('sessions.titleLabel')" :value="session.title" data-testid="session-title" />
              <!-- 短标识与子代理标记（票 05，spec 4.1）：SessionChip 静态形态 -->
              <van-cell v-if="showIdentity" :title="t('sessions.sessionLabel')" data-testid="session-identity">
                <template #value>
                  <SessionChip :name="identityName" :short-key="session.short_key" :sub-agent="session.sub_agent" />
                </template>
              </van-cell>
              <van-cell v-if="session.project_name !== undefined" :title="t('request.project')" :value="session.project_name" />
              <van-cell v-if="session.cwd !== undefined" :title="t('request.workingDir')" :label="session.cwd" />
              <van-cell :title="t('sessions.tokenLabel')" :value="session.token_name ?? '—'" />
              <van-cell :title="t('sessions.queuedLabel')" :value="String(session.queued_instructions)" data-testid="session-queued" />
              <van-cell v-if="session.last_event_at !== undefined && session.last_event_at !== null" :title="t('sessions.lastEvent')" :value="formatDate(session.last_event_at)" />
            </van-cell-group>
          </aside>

          <div class="session-detail__main">
            <van-tabs v-model:active="activeTab" class="session-detail__tabs" @change="switchTab">
            <!-- 收件箱（票 05）：默认页签，本会话的待处理与提醒都在这里 -->
            <van-tab :title="t('sessions.inboxTab')" name="inbox">
              <!-- 注意：prop 名带大写 I，绑定必须写 :sessionID（:session-id
                   会被 Vue 识别成 sessionId，接不上这个 prop）。 -->
              <SessionInboxPanel :sessionID="sessionID" />
            </van-tab>

            <!-- 指令队列 -->
            <van-tab :title="t('sessions.instructions')">
              <!-- 表单只在本机行可留话时出现（票 70）；真正的代理行由网页在跑，
                   不出表单、给一行去对话页发消息的说明；没装 hook / 加载中 /
                   加载失败给对应的说明行。送达时机固定“下一轮结束”。 -->
              <template v-if="!instructionIsProxyRow">
                <van-form v-if="holdAvailable" @submit="send">
                  <!-- 指令模板（票 P2-04）：点一条填入输入框，可再改。 -->
                  <div v-if="instructionTemplates.length > 0" class="session-detail__templates" data-testid="instruction-templates">
                    <button
                      v-for="(template, index) in instructionTemplates"
                      :key="index"
                      type="button"
                      class="session-detail__template"
                      data-testid="instruction-template"
                      @click="fillInstruction(template)"
                    >
                      {{ template }}
                    </button>
                  </div>
                  <van-cell-group inset>
                    <van-field
                      v-model="body"
                      type="textarea"
                      rows="2"
                      autosize
                      maxlength="9000"
                      show-word-limit
                      :placeholder="t('sessions.instructionPlaceholder')"
                      data-testid="instruction-body"
                    />
                  </van-cell-group>
                  <p v-if="bodyTooLong" class="session-detail__error">{{ t('sessions.instructionRule') }}</p>
                  <div class="session-detail__send">
                    <van-button
                      round
                      type="primary"
                      size="small"
                      native-type="submit"
                      :loading="holdSending || refreshing"
                      :disabled="holdDisabled"
                      data-testid="instruction-send"
                    >
                      {{ t('sessions.sendInstruction') }}
                    </van-button>
                  </div>
                </van-form>
                <p class="session-detail__hold-note" data-testid="instruction-note">
                  {{ holdNoteKey === '' ? t('inbox.stopPendingHint') : t(holdNoteKey) }}
                </p>
              </template>
              <p v-else class="session-detail__remote-row" data-testid="instruction-remote-row">
                {{ t('holdInterject.remoteRow') }}
              </p>

              <van-empty v-if="instructions.length === 0" :description="t('sessions.instructionsEmpty')" data-testid="instructions-empty" />
              <van-cell-group v-else inset data-testid="instructions-list">
                <van-cell v-for="item in instructions" :key="item.id">
                  <template #title>
                    <span class="session-detail__body">{{ item.body }}</span>
                  </template>
                  <template #label>
                    {{ formatDate(item.created_at) }} ·
                    <van-tag :type="item.status === 'queued' ? 'primary' : 'default'">
                      {{ instructionStatusLabel(item.status) }}
                    </van-tag>
                    <span v-if="item.status === 'queued'" class="session-detail__deliver-plan" data-testid="deliver-plan">
                      · {{ deliverPlanLabel(item) }}
                    </span>
                    <span v-if="item.delivered_at !== null"> · {{ formatDate(item.delivered_at) }}</span>
                  </template>
                  <template #right-icon>
                    <van-button
                      v-if="item.status === 'queued'"
                      size="mini"
                      plain
                      round
                      type="danger"
                      :data-testid="`cancel-${item.id}`"
                      @click="cancel(item)"
                    >
                      {{ t('sessions.cancelInstruction') }}
                    </van-button>
                  </template>
                </van-cell>
              </van-cell-group>
            </van-tab>

            <!-- 时间线：只含元数据 -->
            <van-tab :title="t('sessions.timelineTab')" name="timeline">
              <div class="session-detail__timeline-head">
                <van-button size="mini" plain round data-testid="timeline-refresh" @click="loadEvents">
                  {{ t('common.refresh') }}
                </van-button>
              </div>
              <van-empty v-if="eventsLoaded && events.length === 0" :description="t('sessions.timelineEmpty')" data-testid="timeline-empty" />
              <van-cell-group v-else-if="events.length > 0" inset data-testid="timeline-list">
                <van-cell v-for="ev in events" :key="ev.id">
                  <template #title>
                    <span class="session-detail__event">{{ ev.event }}</span>
                    <van-tag type="primary">{{ outcomeLabel(ev.outcome) }}</van-tag>
                  </template>
                  <template #label>
                    {{ formatDate(ev.created_at) }} · HTTP {{ ev.http_status }} · {{ ev.latency_ms }}ms
                    <span v-if="ev.request_id !== ''"> · {{ ev.request_id }}</span>
                  </template>
                </van-cell>
              </van-cell-group>
              <van-loading v-else-if="!eventsLoaded" class="session-detail__loading" />
            </van-tab>
            </van-tabs>
          </div>
        </div>
      </div>
    </template>
  </div>
</template>

<style lang="scss" scoped>
.session-detail {
  padding-bottom: calc(60px + var(--sp-4));

  &__loading {
    padding: var(--sp-6);
    text-align: center;
  }

  &__content {
    padding: var(--sp-3) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
  }

  // 桌面端两栏：摘要吸顶在左，指令/时间线占主区；窄宽度纵向堆叠。
  &__panes {
    display: block;
  }

  &__aside {
    min-width: 0;
  }

  &__main {
    min-width: 0;
  }

  @media (min-width: 1024px) {
    &__panes {
      display: grid;
      grid-template-columns: 300px minmax(0, 1fr);
      gap: var(--sp-5);
      align-items: start;
    }

    &__aside {
      position: sticky;
      top: 76px;
    }
  }

  &__meta {
    margin-top: 0;
  }

  &__tabs {
    margin-top: var(--sp-4);

    // 面板顶部留白：指令输入卡与标签栏脱开，时间线列表同样受益。
    :deep(.van-tabs__content),
    :deep(.van-tab__panel) {
      padding-top: var(--sp-3);
    }

    // 指令输入自成一张卡：与下方队列列表隔开。
    :deep(.van-form .van-cell-group--inset) {
      margin-bottom: var(--sp-2);
    }
  }

  &__timeline-head {
    margin: var(--sp-2) 0;
    text-align: right;
  }

  &__send {
    margin: var(--sp-2) 0 var(--sp-3);
    text-align: right;
  }

  &__error {
    color: var(--danger);
    font-size: var(--fs-12);
    margin: var(--sp-1) 0 0;
  }

  &__remote-row {
    margin: 0 var(--sp-1) var(--sp-3);
    font-size: var(--fs-13);
    color: var(--ink-3);
  }

  &__hold-note {
    margin: 0 var(--sp-1) var(--sp-3);
    font-size: var(--fs-11);
    color: var(--ink-4);
  }

  &__deliver-plan {
    color: var(--ink-3);
  }

  // 指令模板标签（票 P2-04）：点一条填入输入框。
  &__templates {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    margin: 0 var(--sp-1) var(--sp-2);
  }

  &__template {
    max-width: 100%;
    padding: 3px 10px;
    border: 1px solid var(--accent-tint-strong);
    border-radius: 12px;
    background: var(--accent-tint);
    color: var(--accent-strong);
    font-size: var(--fs-12);
    line-height: 1.5;
    text-align: left;
    cursor: pointer;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;

    &:active {
      transform: scale(0.98);
    }
  }

  &__body {
    white-space: pre-wrap;
    word-break: break-all;
    font-weight: 500;
    color: var(--ink-1);
  }

  &__event {
    font-family: var(--font-mono);
    font-size: var(--fs-12);
    margin-right: 6px;
    font-weight: 600;
  }
}
</style>
