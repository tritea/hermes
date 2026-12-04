<script setup lang="ts">
// 请求详情与决策（system-design 第 7 节“请求详情”“决策操作”）：
// 完整命令（等宽、纯文本、可折叠、不截断）、来源 Token、工作目录、
// 已等待时长与剩余窗口；高风险写法红色提示；按类型给出决策操作；
// 409 request_not_pending 优雅收场（提示 + 卡片按已处理收走）。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { getRequestDetail } from '@/api/endpoints'
import { viewKindOf } from '@/api/requestContent'
import type { DecisionBody } from '@/api/endpoints'
import type { RequestDetail } from '@/api/schema'
import DecisionPanel from '@/components/DecisionPanel.vue'
import QuestionForm from '@/components/QuestionForm.vue'
import RequestContent from '@/components/RequestContent.vue'
import RiskFlagList from '@/components/RiskFlagList.vue'
import WaitTimer from '@/components/WaitTimer.vue'
import { formatDate } from '@/utils/format'
import { useRealtimeStore } from '@/stores/realtime'
import { useRequestsStore } from '@/stores/requests'
import { StreamEventType, questionContentSchema } from '@/api/schema'
import type { QuestionItem } from '@/api/schema'

// parseQuestionsOrEmpty 把提问正文收敛成表单数据：解析失败返回空数组
// （此时 RequestContent 已回退到原样 JSON 展示）。
function parseQuestionsOrEmpty(d: RequestDetail): QuestionItem[] {
  const parsed = questionContentSchema.safeParse(d.content)
  return parsed.success ? parsed.data.questions : []
}

const questions = computed<QuestionItem[]>(() => (detail.value === null ? [] : parseQuestionsOrEmpty(detail.value)))

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()
const requests = useRequestsStore()
const realtime = useRealtimeStore()

const detail = ref<RequestDetail | null>(null)
const loadFailed = ref(false)
const submitting = ref(false)

const requestID = computed<string>(() => (typeof route.params.id === 'string' ? route.params.id : ''))

const kind = computed(() => (detail.value === null ? 'permission' : viewKindOf(detail.value.kind)))
const isPending = computed(() => detail.value?.status === 'pending')

// statusKey 把状态词收敛成 i18n 键：pending→request.statusPending 等。
function statusKey(status: string): string {
  const known: Record<string, string> = {
    pending: 'request.statusPending',
    approved: 'request.statusApproved',
    denied: 'request.statusDenied',
    denied_interrupt: 'request.statusDeniedInterrupt',
    answered: 'request.statusAnswered',
    handed_back: 'request.statusHandedBack',
    expired: 'request.statusExpired',
    denied_timeout: 'request.statusDeniedTimeout',
    client_gone: 'request.statusClientGone',
    abandoned: 'request.statusAbandoned',
  }
  return known[status] ?? 'request.statusPending'
}

const statusLabel = computed(() => {
  const status = detail.value?.status
  return status === undefined ? '' : t(statusKey(status))
})

const decision = computed(() => detail.value?.decision ?? null)

const answered = computed(() => {
  const d = decision.value
  if (d === null) return null
  const typeKey: Record<string, string> = {
    allow: t('decision.allow'),
    deny: t('decision.deny'),
    handback: t('decision.handback'),
    answer: t('decision.answersSubmit'),
  }
  return typeKey[d.type] ?? d.type
})

const responseLabel = computed(() => {
  const rs = detail.value?.response_status
  if (rs === 'sent') return t('request.responseSent')
  if (rs === 'client_gone') return t('request.responseClientGone')
  if (rs === 'none') return t('request.responseNone')
  return ''
})

onMounted(() => {
  load().catch(() => undefined)
})

async function load(): Promise<void> {
  loadFailed.value = false
  if (requestID.value === '') return
  try {
    detail.value = await getRequestDetail(requestID.value)
  } catch (err) {
    loadFailed.value = true
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// 事件重同步：request.updated 命中本请求时重拉详情（本地倒计时继续走，
// 事件到达时以服务端为准刷新状态与剩余秒数）。
const stopWatchEvents = watch(
  () => realtime.lastSeq,
  () => {
    if (requestID.value === '') return
    const hit = realtime.events.some(
      (ev) => ev.type === StreamEventType.RequestUpdated && ev.ref_id === requestID.value,
    )
    if (hit) load().catch(() => undefined)
  },
)

onBeforeUnmount(() => {
  stopWatchEvents()
})

// decide 提交决策：成功提示并重拉详情（状态已终态，面板消失）；
// 409 提示“请求已经结束”，收件箱卡片在 store 里同步收走。
async function decide(body: DecisionBody): Promise<void> {
  if (requestID.value === '' || submitting.value) return
  submitting.value = true
  try {
    const outcome = await requests.decide(requestID.value, body)
    if (outcome === 'conflict') {
      showToast(t('request.notPending'))
    } else {
      showToast(t('request.submitted'))
    }
    await load()
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('request.submitFailed'))
  } finally {
    submitting.value = false
  }
}

// answerFromForm 提问类的答案提交走同一条 decide 通道。
function answerFromForm(answers: Record<string, string>): void {
  decide({ type: 'answer', answers }).catch(() => undefined)
}

function goBack(): void {
  router.push('/')
}
</script>

<template>
  <div class="request-detail">
    <van-nav-bar :title="t('request.decisionTitle')" left-arrow @click-left="goBack" />

    <van-loading v-if="detail === null && !loadFailed" class="request-detail__loading" />
    <van-empty v-else-if="detail === null" :description="t('common.loadFailed')">
      <van-button size="small" plain @click="load">{{ t('common.retry') }}</van-button>
    </van-empty>

    <template v-else>
      <div class="request-detail__body" data-testid="request-detail">
        <div class="request-detail__head">
          <span class="request-detail__tool">{{ detail.tool_name }}</span>
          <van-tag plain type="primary">{{ statusLabel }}</van-tag>
        </div>
        <p class="request-detail__summary">{{ detail.summary }}</p>

        <RiskFlagList :flags="detail.risk_flags" />

        <van-cell-group inset class="request-detail__meta">
          <van-cell :title="t('request.sourceToken')" :value="detail.token.name" />
          <van-cell :title="t('request.workingDir')" :label="detail.session.cwd" />
          <van-cell v-if="detail.session.project_name !== ''" :title="t('request.project')" :value="detail.session.project_name" />
          <van-cell :title="t('inbox.pending')">
            <template #label>
              <WaitTimer
                :created-at="detail.created_at"
                :wait-until="detail.wait_until ?? null"
                :seconds-left="detail.seconds_left"
              />
            </template>
          </van-cell>
          <van-cell :title="t('tokens.createdAt')" :value="formatDate(detail.created_at)" />
        </van-cell-group>

        <RequestContent :detail="detail" />

        <template v-if="isPending">
          <QuestionForm
            v-if="kind === 'question' && questions.length > 0"
            :questions="questions"
            :disabled="submitting"
            @submit="answerFromForm"
          />
          <DecisionPanel :kind="kind" :submitting="submitting" @decide="decide" />
        </template>

        <div v-else class="request-detail__resolved" data-testid="request-resolved">
          <van-cell-group inset>
            <van-cell :title="t('request.decidedAs')" :value="answered ?? statusLabel" />
            <van-cell v-if="decision !== null && decision.message !== undefined" :title="t('request.decisionMessage')" :label="decision.message" />
            <van-cell v-if="decision !== null && decision.answers !== undefined" :title="t('request.decisionAnswers')">
              <template #label>
                <span v-for="(value, key) in decision.answers" :key="key" class="request-detail__answer">
                  {{ key }}: {{ value }}
                </span>
              </template>
            </van-cell>
            <van-cell v-if="responseLabel !== ''" :title="t('request.responseStatus')" :value="responseLabel" />
          </van-cell-group>
        </div>
      </div>
    </template>
  </div>
</template>

<style lang="scss" scoped>
.request-detail {
  padding-bottom: 32px;

  &__loading {
    padding: 32px;
    text-align: center;
  }

  &__body {
    padding: 8px 12px;
  }

  &__head {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  &__tool {
    font-size: 16px;
    font-weight: 600;
  }

  &__summary {
    font-size: 13px;
    color: var(--van-text-color-2, #646566);
    margin: 6px 0;
    white-space: pre-wrap;
  }

  &__meta {
    margin: 8px 0;
  }

  &__resolved {
    margin-top: 16px;
  }

  &__answer {
    display: block;
  }
}
</style>
