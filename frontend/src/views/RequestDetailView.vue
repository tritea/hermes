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
import { getRequestDetail, getSettings, listRequests } from '@/api/endpoints'
import { viewKindOf } from '@/api/requestContent'
import type { DecisionBody } from '@/api/endpoints'
import type { RequestDetail, UserSettings } from '@/api/schema'
import DecisionPanel from '@/components/DecisionPanel.vue'
import QuestionForm from '@/components/QuestionForm.vue'
import RequestContent from '@/components/RequestContent.vue'
import RiskFlagList from '@/components/RiskFlagList.vue'
import WaitTimer from '@/components/WaitTimer.vue'
import { formatDate } from '@/utils/format'
import AppHeader from '@/components/AppHeader.vue'
import ShortcutHelp from '@/components/ShortcutHelp.vue'
import { useKeyboardShortcuts } from '@/keyboard/shortcuts'
import { useRealtimeStore } from '@/stores/realtime'
import { useRequestsStore } from '@/stores/requests'
import { StreamEventType, questionContentSchema } from '@/api/schema'
import type { QuestionItem } from '@/api/schema'
import { signApproval, verifyPermissionRequest } from '@/security/signing'
import { getPairedProxy } from '@/security/pairing'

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
// 票 28：本次在详情页用“本对话内不再询问”放行——重拉详情后仍能在决策
// 痕迹里区分“已允许”与“本次对话内已允许”（服务器不落库，记忆只在本次
// 会话进程内有效）。
const rememberedHere = ref(false)
// 快捷文案模板（票 P2-04）：读取失败按空列表处理，不影响决策。
const settingsRow = ref<UserSettings | null>(null)
const decisionPanel = ref<{ focusDenyMessage: () => void } | null>(null)

const requestID = computed<string>(() => (typeof route.params.id === 'string' ? route.params.id : ''))

const kind = computed(() => (detail.value === null ? 'permission' : viewKindOf(detail.value.kind)))
const isPending = computed(() => detail.value?.status === 'pending')
// 票 28：只有远程助手会话的权限请求显示“本对话内不再询问”（提问、计划
// 审批与本机上报会话都不显示）。
const rememberVisible = computed(
  () =>
    detail.value !== null &&
    detail.value.kind === 'permission' &&
    detail.value.token.purpose === 'agent' &&
    isPending.value,
)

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
  // 票 28：带“本对话内不再询问”的允许与普通允许分开显示。
  if (rememberedHere.value && d.type === 'allow') return t('request.decidedRemembered')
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
  getSettings()
    .then((row) => {
      settingsRow.value = row
    })
    .catch(() => undefined)
})

// J/K 在详情页移动选中：按 pending 列表的顺序跳到上一条/下一条请求。
async function moveSelection(delta: number): Promise<void> {
  try {
    const pending = await listRequests('pending', 1, 50)
    if (pending.length < 2) return
    const index = pending.findIndex((item) => item.id === requestID.value)
    if (index < 0) return
    const next = pending[(index + delta + pending.length) % pending.length]
    if (next !== undefined && next.id !== requestID.value) await router.push(`/requests/${next.id}`)
  } catch {
    // 拉取失败时静默：快捷键不是主路径。
  }
}

function shortcutDeny(): void {
  if (!isPending.value || submitting.value) return
  decide({ type: 'deny' }).catch(() => undefined)
}

function shortcutHandback(): void {
  if (!isPending.value || submitting.value) return
  decide({ type: 'handback' }).catch(() => undefined)
}

useKeyboardShortcuts({
  next: () => void moveSelection(1),
  previous: () => void moveSelection(-1),
  deny: shortcutDeny,
  handback: shortcutHandback,
  'focus-deny': () => decisionPanel.value?.focusDenyMessage(),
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

// 路由切到另一条请求（J/K 导航）时复用同一个组件：按新 ID 重拉。
const stopWatchRoute = watch(requestID, () => {
  rememberedHere.value = false // 票 28：换到另一条请求时不带旧记忆标记
  load().catch(() => undefined)
})

onBeforeUnmount(() => {
  stopWatchEvents()
  stopWatchRoute()
})

// withApproval 给 allow 决策补上本机签名（票 24/28）：代理发过挑战时，
// 已配对设备对挑战签名——普通允许与“本对话内不再询问”走同一条路；
// 未配对/验签失败返回 null（调用方提示并中止）。
async function withApproval(body: DecisionBody): Promise<DecisionBody | null> {
  if (body.type !== 'allow' || detail.value === null) return body
  const challenge = detail.value.agent_challenge
  if (challenge == null || challenge.proxy_fp === '' || challenge.proxy_sig === '') return body
  const record = await getPairedProxy(challenge.proxy_fp)
  if (record === undefined) {
    showToast(t('sessions.chatPermNeedsPairing'))
    return null
  }
  const verified = await verifyPermissionRequest(
    challenge.proxy_fp,
    challenge,
    detail.value.session.id,
    detail.value.tool_name,
    detail.value.content ?? {},
  )
  if (!verified) {
    showToast(t('sessions.chatPermUnverified'))
    return null
  }
  const approval = await signApproval(challenge.proxy_fp, challenge, detail.value.tool_name, detail.value.content ?? {})
  return { ...body, approval }
}

// decide 提交决策：成功提示并重拉详情（状态已终态，面板消失）；
// 409 提示“请求已经结束”，收件箱卡片在 store 里同步收走。
async function decide(body: DecisionBody): Promise<void> {
  if (requestID.value === '' || submitting.value) return
  submitting.value = true
  try {
    const outgoing = await withApproval(body)
    if (outgoing === null) return // 未配对/验签失败：toast 已提示
    const outcome = await requests.decide(requestID.value, outgoing)
    if (outcome === 'conflict') {
      showToast(t('request.notPending'))
    } else {
      const remembered = outgoing.type === 'allow' && outgoing.remember_tool === true
      if (remembered) rememberedHere.value = true
      showToast(remembered ? t('request.submittedRemembered') : t('request.submitted'))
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
    <AppHeader :title="t('request.decisionTitle')" back @back="goBack" />

    <van-loading v-if="detail === null && !loadFailed" class="request-detail__loading" vertical />
    <van-empty v-else-if="detail === null" :description="t('common.loadFailed')">
      <van-button size="small" plain type="primary" @click="load">{{ t('common.retry') }}</van-button>
    </van-empty>

    <template v-else>
      <div class="request-detail__body" data-testid="request-detail">
        <div class="request-detail__head">
          <span class="request-detail__tool">{{ detail.tool_name }}</span>
          <van-tag :type="isPending ? 'primary' : 'default'">{{ statusLabel }}</van-tag>
          <ShortcutHelp class="request-detail__help" />
        </div>
        <p class="request-detail__summary">{{ detail.summary }}</p>

        <!-- 票 27：代理本机判定红色高风险——醒目警示条（yellow 维持现状）。 -->
        <p
          v-if="detail.agent_risk === 'red'"
          class="request-detail__high-risk"
          data-testid="request-high-risk"
        >{{ t('request.agentHighRisk') }}</p>

        <RiskFlagList :flags="detail.risk_flags" />

        <!-- 桌面端两栏：左列命令与元信息，右列吸顶决策面板；窄宽度自动堆叠 -->
        <div class="request-detail__cols">
          <div class="request-detail__main">
            <van-cell-group inset class="request-detail__meta">
              <van-cell :title="t('request.sourceToken')" :value="detail.token.name" />
              <van-cell :title="t('request.workingDir')" :label="detail.session.cwd" />
              <van-cell v-if="detail.session.project_name !== ''" :title="t('request.project')" :value="detail.session.project_name" />
              <van-cell title-class="request-detail__wait-title">
                <template #title>
                  <span class="request-detail__wait-label">{{ t('request.waitedFor') }}</span>
                </template>
                <template #label>
                  <WaitTimer
                    compact
                    :created-at="detail.created_at"
                    :wait-until="detail.wait_until ?? null"
                    :seconds-left="detail.seconds_left"
                  />
                </template>
              </van-cell>
              <van-cell :title="t('tokens.createdAt')" :value="formatDate(detail.created_at)" />
            </van-cell-group>

            <RequestContent :detail="detail" />
          </div>

          <aside class="request-detail__side">
            <template v-if="isPending">
              <QuestionForm
                v-if="kind === 'question' && questions.length > 0"
                :questions="questions"
                :disabled="submitting"
                @submit="answerFromForm"
              />
              <div class="request-detail__decide card">
                <DecisionPanel
                  ref="decisionPanel"
                  :kind="kind"
                  :submitting="submitting"
                  :reject-templates="settingsRow?.reject_templates ?? []"
                  :remember-visible="rememberVisible"
                  @decide="decide"
                />
              </div>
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
          </aside>
        </div>
      </div>
    </template>
  </div>
</template>

<style lang="scss" scoped>
.request-detail {
  padding-bottom: var(--sp-6);

  &__loading {
    padding: var(--sp-6);
    text-align: center;
  }

  &__body {
    padding: var(--sp-3) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
  }

  &__head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }

  &__tool {
    font-size: var(--fs-17);
    font-weight: 600;
    color: var(--ink-1);
    font-family: var(--font-mono);
  }

  &__help {
    margin-left: auto;
  }

  &__summary {
    font-size: var(--fs-13);
    line-height: 1.6;
    color: var(--ink-2);
    margin: 6px 0 var(--sp-2);
    white-space: pre-wrap;
    word-break: break-all;
  }

  &__meta {
    margin: var(--sp-3) 0;
  }

  // 票 27：本机判定高风险——实心红条（与对话内审批卡同一视觉）。
  &__high-risk {
    margin: var(--sp-2) 0 0;
    padding: var(--sp-1) var(--sp-2);
    border-radius: var(--radius-sm);
    background: var(--danger, #e5484d);
    color: #fff;
    font-size: var(--fs-13);
    font-weight: 700;
  }

  &__wait-label {
    font-size: var(--fs-14);
    color: var(--ink-1);
  }

  // 决策区：白卡+投影，视觉上“钉住”，与上方信息区分层。
  // 桌面端右列吸顶，像一个常驻的审批托盘；窄宽度堆叠回正文之后。
  &__cols {
    display: block;
  }

  &__main {
    min-width: 0;
  }

  &__side {
    min-width: 0;
  }

  @media (min-width: 1024px) {
    &__cols {
      display: grid;
      grid-template-columns: minmax(0, 1fr) 360px;
      gap: var(--sp-5);
      align-items: start;
    }

    &__side {
      position: sticky;
      top: 76px;
    }
  }

  &__decide {
    padding: var(--sp-4);
    box-shadow: var(--shadow-md);
    border-radius: var(--radius-md);

    // 面板自身的外距并进卡片内边距，两栏/堆叠两种布局里间距一致。
    :deep(.decision-panel) {
      margin-top: 0;
    }
  }

  &__resolved {
    margin-top: var(--sp-4);

    @media (min-width: 1024px) {
      margin-top: 0;
    }
  }

  &__answer {
    display: block;
  }
}
</style>
