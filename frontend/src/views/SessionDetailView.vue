<script setup lang="ts">
// 会话详情（api.md 第 8 节，票 14）：会话摘要、指令队列（列表、提交、
// 撤销排队中的指令）与事件时间线（只含元数据：事件名、处理结果、
// HTTP 状态、延迟与请求 ID，不含载荷内容）。
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast, showConfirmDialog, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { cancelInstruction, createInstruction, getClaudeSession, listInstructions, listSessionEvents } from '@/api/endpoints'
import type { Instruction, SessionDetail, SessionEvent } from '@/api/schema'
import { formatDate } from '@/utils/format'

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

const body = ref('')
const sending = ref(false)
const bodyTooLong = computed(() => body.value.length > BODY_MAX)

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

// outcomeLabel 入口记录的处理结果（system-design 1.2 的封闭词汇）。
function outcomeLabel(outcome: string): string {
  const keys: Record<string, string> = {
    held: 'sessions.outcomeHeld',
    passed: 'sessions.outcomePassed',
    rejected: 'sessions.outcomeRejected',
    unhandled: 'sessions.outcomeUnhandled',
    shed: 'sessions.outcomeShed',
    failed: 'sessions.outcomeFailed',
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

onMounted(() => {
  refresh().catch(() => undefined)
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
  } catch (err) {
    loadFailed.value = true
    if (err instanceof ApiError && err.status === 404) {
      sessionMissing.value = true
      return
    }
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// switchTab 首次进入时间线 tab 时拉取；之后用刷新按钮更新。
async function switchTab(name: string | number): Promise<void> {
  if (name === 'timeline' && !eventsLoaded.value) await loadEvents()
}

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
  sending.value = true
  try {
    await createInstruction(sessionID.value, text)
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
    <van-nav-bar :title="t('sessions.detailTitle')" left-arrow @click-left="goBack" />

    <van-loading v-if="loadFailed && !sessionMissing && session === null" class="session-detail__loading" />

    <van-empty v-if="sessionMissing" :description="t('sessions.sessionMissing')" data-testid="session-missing" />
    <template v-else-if="session !== null && !sessionMissing">
      <van-cell-group inset class="session-detail__meta">
        <van-cell :title="t('sessions.detailTitle')" :value="stateLabel(session)" data-testid="session-state" />
        <van-cell v-if="session.project_name !== undefined" :title="t('request.project')" :value="session.project_name" />
        <van-cell v-if="session.cwd !== undefined" :title="t('request.workingDir')" :label="session.cwd" />
        <van-cell :title="t('sessions.tokenLabel')" :value="session.token_name ?? '—'" />
        <van-cell :title="t('sessions.queuedLabel')" :value="String(session.queued_instructions)" data-testid="session-queued" />
        <van-cell v-if="session.last_event_at !== undefined && session.last_event_at !== null" :title="t('sessions.lastEvent')" :value="formatDate(session.last_event_at)" />
      </van-cell-group>

      <van-tabs class="session-detail__tabs" @change="switchTab">
        <!-- 指令队列 -->
        <van-tab :title="t('sessions.instructions')">
          <van-form @submit="send">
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
                <span v-if="item.delivered_at !== null"> · {{ formatDate(item.delivered_at) }}</span>
              </template>
              <template #right-icon>
                <van-button
                  v-if="item.status === 'queued'"
                  size="mini"
                  plain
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
            <van-button size="mini" plain data-testid="timeline-refresh" @click="loadEvents">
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
    </template>
  </div>
</template>

<style lang="scss" scoped>
.session-detail {
  padding-bottom: 60px;

  &__loading {
    padding: 32px;
    text-align: center;
  }

  &__meta {
    margin-top: 8px;
  }

  &__tabs {
    margin-top: 12px;
  }

  &__timeline-head {
    margin: 8px 16px;
    text-align: right;
  }

  &__send {
    margin: 10px 16px;
    text-align: right;
  }

  &__error {
    color: var(--van-danger-color, #ee0a24);
    font-size: 12px;
    margin: 6px 16px;
  }

  &__body {
    white-space: pre-wrap;
    word-break: break-all;
  }

  &__event {
    font-family: monospace;
    font-size: 12px;
    margin-right: 6px;
  }
}
</style>
