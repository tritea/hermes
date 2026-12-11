<script setup lang="ts">
// 会话详情（api.md 第 8 节，票 14/05）：会话摘要、收件箱页签（本会话的
// 待处理与提醒，票 05）、指令队列（列表、提交、撤销排队中的指令）与事
// 件时间线（只含元数据：事件名、处理结果、HTTP 状态、延迟与请求 ID，
// 不含载荷内容）。
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast, showConfirmDialog, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { cancelInstruction, createInstruction, getClaudeSession, getSettings, listInstructions, listSessionEvents } from '@/api/endpoints'
import type { Instruction, SessionDetail, SessionEvent } from '@/api/schema'
import { formatDate } from '@/utils/format'
import AppHeader from '@/components/AppHeader.vue'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import SessionChip from '@/components/SessionChip.vue'
import SessionInboxPanel from '@/components/SessionInboxPanel.vue'
import { useNoticesStore } from '@/stores/notices'
import { useRealtimeStore } from '@/stores/realtime'
import { useRequestsStore } from '@/stores/requests'

const BODY_MAX = 9000

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()

const sessionID = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))
const session = ref<SessionDetail | null>(null)
const instructions = ref<Instruction[]>([])
const events = ref<SessionEvent[]>([])
const eventsLoaded = ref(false)
const loadFailed = ref(false)
// sessionMissing 404：未知或不属于当前用户（api.md 第 2 节）。
const sessionMissing = ref(false)

const realtime = useRealtimeStore()
// 收件箱页签（票 05）的数据源：全局 store，由长轮询喂，本页按会话 ID 过滤。
const requests = useRequestsStore()
const notices = useNoticesStore()

const body = ref('')
// 送达时机（ADR-0008）：默认下一轮结束；可同时选择下次提交提示词。
const deliverOnStop = ref(true)
const deliverOnPrompt = ref(false)
const sending = ref(false)
const bodyTooLong = computed(() => body.value.length > BODY_MAX)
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

// identityName 会话展示名（spec 4.1）：title 优先，回退后端拼好的
// display_name，再回退项目名；与组头、提醒行的取名同一优先级。
const identityName = computed(() => {
  const row = session.value
  if (row === null) return ''
  if (row.title !== undefined && row.title !== '') return row.title
  if (row.display_name !== '') return row.display_name
  return row.project_name ?? ''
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
    const [detail, queue] = await Promise.all([
      getClaudeSession(sessionID.value),
      listInstructions(sessionID.value),
    ])
    session.value = detail
    instructions.value = queue
    // ?tab=chat 只对远程会话生效：深链落点是对话工作台（remote-agent 票
    // 08 的 /chat/:id，独立视图 + 左侧列表可切换）。replace 掉带参中间态，
    // 返回键不会落回 detail?tab=chat 再弹一次；hook 会话没有对话工作台，
    // 查询参数无效时留在收件箱。
    if (route.query.tab === 'chat' && detail.source === 'agent') {
      void router.replace(`/chat/${sessionID.value}`)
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

// 远程会话（remote-agent 票 04，spec 3.11）：source=agent 的会话才显示
// “对话”页签；旧服务端缺 source 解析为 hook，hook 会话不出现。
const isRemote = computed(() => session.value?.source === 'agent')
// steering 标注（spec 3.5）：会话 running 时发消息并入当前轮，面板旁注。
const chatRunning = computed(() => session.value?.state === 'running')
// chatOpened 首次进入对话页签才挂载面板（契约“打开页签拉”）：详情页
// 打开时不为还没看过的消息流打接口；挂载后常驻，事件增量在后台继续跟进。
const chatOpened = ref(false)
// 初始页签（remote-agent 票 05）：新建/续开远程会话后跳转带 ?tab=chat，
// 详情页按查询参数落在对话页签；参数缺失或会话非远程（页签不存在）时
// 保持默认收件箱。
const activeTab = ref('inbox')

// switchTab 每次进入时间线 tab 都重新拉取：挂起中的 Stop 在入口记录落库
// 后才会出现，回来切 tab 时不能拿旧列表。
async function switchTab(name: string | number): Promise<void> {
  if (name === 'timeline') await loadEvents()
  if (name === 'chat') chatOpened.value = true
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

async function send(): Promise<void> {
  if (sending.value) return
  const text = body.value.trim()
  if (text === '' || text.length > BODY_MAX) {
    showToast(t('sessions.instructionRule'))
    return
  }
  if (!deliverOnStop.value && !deliverOnPrompt.value) {
    showToast(t('sessions.deliverRequired'))
    return
  }
  sending.value = true
  try {
    await createInstruction(sessionID.value, text, deliverOnStop.value, deliverOnPrompt.value)
    body.value = ''
    showSuccessToast(t('sessions.sendInstruction'))
    instructions.value = await listInstructions(sessionID.value)
    session.value = await getClaudeSession(sessionID.value)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('sessions.sendFailed'))
  } finally {
    sending.value = false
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
    instructions.value = instructions.value.map((it) => (it.id === item.id ? { ...it, status: 'cancelled' } : it))
    session.value = await getClaudeSession(sessionID.value)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('sessions.cancelFailed'))
  }
}

function goBack(): void {
  router.push('/sessions')
}
</script>

<template>
  <div class="session-detail">
    <AppHeader :title="t('sessions.detailTitle')" back @back="goBack" />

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

            <!-- 对话页签（remote-agent 票 04，spec 3.11）：仅远程会话显示；
                 首次进入才挂载面板，prop 绑定同上须写 :sessionID。 -->
            <van-tab v-if="isRemote" :title="t('sessions.chatTab')" name="chat">
              <SessionChatPanel
                v-if="chatOpened"
                :sessionID="sessionID"
                :running="chatRunning"
                :ended="session.state === 'ended'"
              />
            </van-tab>

            <!-- 指令队列 -->
            <van-tab :title="t('sessions.instructions')">
              <van-form @submit="send">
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
                <div class="session-detail__deliver" data-testid="instruction-deliver">
                  <span class="session-detail__deliver-label">{{ t('sessions.deliverOn') }}</span>
                  <van-checkbox v-model="deliverOnStop" shape="square" data-testid="deliver-stop">
                    {{ t('sessions.deliverStop') }}
                  </van-checkbox>
                  <van-checkbox v-model="deliverOnPrompt" shape="square" data-testid="deliver-prompt">
                    {{ t('sessions.deliverPrompt') }}
                  </van-checkbox>
                </div>
                <p v-if="bodyTooLong" class="session-detail__error">{{ t('sessions.instructionRule') }}</p>
                <div class="session-detail__send">
                  <van-button round type="primary" size="small" native-type="submit" :loading="sending" data-testid="instruction-send">
                    {{ t('sessions.sendInstruction') }}
                  </van-button>
                </div>
              </van-form>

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

  // 指令模板标签（票 P2-04）：点一条填入输入框。
  &__deliver {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-2) var(--sp-1);
    font-size: var(--fs-13);
    color: var(--ink-2);

    :deep(.van-checkbox__label) {
      font-size: var(--fs-13);
    }
  }

  &__deliver-label {
    color: var(--ink-3);
  }

  &__deliver-plan {
    color: var(--ink-3);
  }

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
