<script setup lang="ts">
// 对话内权限审批卡（remote-agent 票 09，spec 决策 13）：claude 发起权限
// 请求时卡片实时出现在消息流底部，就地批准/拒绝（可附言、可打断），
// 决策后转已决策态随流上滚。决策走既有 REST（POST /requests/{id}/decision），
// 本组件只拼决策体并上抛，提交与对账在面板里——收件箱入口不受影响
// （并行保留的审批路径，spec 决策 13）。
// 契约边界：决策附言是 deny-only（model/request_decision.go 的校验表），
// 所以“批准”不带附言；拒绝可附言 + 可同时打断当前轮（interrupt）。
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DecisionBody } from '@/api/endpoints'
import type { ChallengeState } from '@/components/chatPermissions'
import { secondsLeftOf } from '@/utils/format'
import { useTicker } from '@/utils/ticker'
import WaitTimer from '@/components/WaitTimer.vue'

// PermCardView 是面板维护的卡片视图：status 封闭词汇 pending/approved/
// denied/timeout/handled，deciding 是决策提交在途，contentText 是工具输入
// 的代码块文本（详情拉取后填，未拉到时回退摘要行）。
export interface PermCardView {
  id: string
  toolName: string
  summary: string
  createdAt: string
  waitUntil: string | null
  secondsLeft: number
  status: 'pending' | 'approved' | 'denied' | 'timeout' | 'handled'
  deciding: boolean
  contentText: string
  // 票 24：代理挑战的本地验签结果（undefined=旧助手，无挑战）。
  challengeState?: ChallengeState
  // 票 27：代理本机判定的风险分级（red 显示醒目警示条）。
  agentRisk?: string
  // 票 28：远程助手会话的权限请求——显示“本对话内不再询问”。
  agentSession?: boolean
  // 票 28：本次允许带了记忆标记（已决策标签据此区分）。
  rememberTool?: boolean
}

const props = defineProps<{ card: PermCardView; denyOnTimeout: boolean }>()
const emit = defineEmits<{ decide: [body: DecisionBody] }>()

const { t } = useI18n({ useScope: 'global' })

const isPending = computed(() => props.card.status === 'pending')

// 票 27：代理本机判定为红色高风险——醒目警示条（yellow 维持现状）。
const highRisk = computed(() => props.card.agentRisk === 'red')

// 票 24（方向 2）：挑战验签失败或本机未配对时禁止批准（Deny 永远可用）；
// 验签失败给出红色警告“可能被篡改”。
const challengeInvalid = computed(
  () => props.card.challengeState === 'invalid' || props.card.challengeState === 'no_pairing',
)
const allowDisabled = computed(() => props.card.deciding || challengeInvalid.value)

// 剩余自动拒绝的秒数：wait_until 有值时本地逐秒走动（useTicker 与
// WaitTimer 同一信号源），窗口已过或没有窗口就不给提示行。
const now = useTicker()
const denyInSeconds = computed(() => {
  if (!props.denyOnTimeout || props.card.waitUntil === null) return 0
  return secondsLeftOf(props.card.waitUntil, now.value)
})

// denyForm 是附言拒绝的展开态与输入；interrupt 是“拒绝并停止”的勾选
// （deny 才允许带，契约 deny_only）。
const denyFormOpen = ref(false)
const denyMessage = ref('')
const interrupt = ref(false)

// 已决策标签：带“本对话内不再询问”的允许与普通允许区分开（票 28）。
const decidedLabelKey = computed(() =>
  props.card.status === 'approved' && props.card.rememberTool === true
    ? 'sessions.chatPermDecided_approvedRemembered'
    : `sessions.chatPermDecided_${props.card.status}`,
)

function allow(): void {
  if (allowDisabled.value) return
  emit('decide', { type: 'allow' })
}

// 票 28：本对话内不再询问——同样是一次 allow（已配对时照常自动签名），
// 只是多带 remember_tool；高风险操作仍会询问（代理只自动放行黄/绿）。
function remember(): void {
  if (allowDisabled.value) return
  emit('decide', { type: 'allow', remember_tool: true })
}

function denyPlain(): void {
  if (props.card.deciding) return
  emit('decide', { type: 'deny' })
}

function submitDenyWithMessage(): void {
  if (props.card.deciding) return
  const message = denyMessage.value.trim()
  denyFormOpen.value = false
  if (interrupt.value) {
    emit('decide', { type: 'deny', interrupt: true, message: message === '' ? undefined : message })
    return
  }
  emit('decide', message === '' ? { type: 'deny' } : { type: 'deny', message })
}
</script>

<template>
  <article
    class="chat-perm"
    :class="`chat-perm--${props.card.status}`"
    data-testid="chat-permission-card"
    :data-status="props.card.status"
  >
    <header class="chat-perm__head">
      <span class="chat-perm__kind">{{ t('sessions.chatPermTitle') }}</span>
      <span class="chat-perm__tool" data-testid="chat-perm-tool">{{ props.card.toolName }}</span>
      <WaitTimer v-if="isPending" class="chat-perm__timer" :created-at="props.card.createdAt" :wait-until="props.card.waitUntil" :seconds-left="props.card.secondsLeft" />
      <span
        v-else
        class="chat-perm__decided"
        data-testid="chat-perm-decided"
      >{{ t(decidedLabelKey) }}</span>
    </header>

    <!-- 票 27：本机判定高风险（红）的醒目警示条。 -->
    <p v-if="highRisk" class="chat-perm__high-risk" data-testid="chat-perm-high-risk">
      {{ t('sessions.chatPermHighRisk') }}
    </p>

    <p class="chat-perm__summary">{{ props.card.summary }}</p>

    <!-- 工具输入摘要（票 09）：markdown 代码块等宽展示；详情未拉到时不占位 -->
    <pre v-if="props.card.contentText !== ''" class="chat-perm__content mono-text" data-testid="chat-perm-content">{{ props.card.contentText }}</pre>

    <p
      v-if="isPending && props.card.challengeState === 'invalid'"
      class="chat-perm__warn"
      data-testid="chat-perm-warn-invalid"
    >{{ t('sessions.chatPermTampered') }}</p>
    <p
      v-else-if="isPending && props.card.challengeState === 'no_pairing'"
      class="chat-perm__warn"
      data-testid="chat-perm-warn-unpaired"
    >{{ t('sessions.chatPermNeedsPairing') }}</p>

    <p v-if="isPending && denyInSeconds > 0" class="chat-perm__hint" data-testid="chat-perm-hint">
      {{ t('sessions.chatPermTimeoutHint', { n: denyInSeconds }) }}
    </p>

    <div v-if="isPending" class="chat-perm__actions">
      <van-button
        size="small"
        round
        type="primary"
        :loading="props.card.deciding"
        :disabled="allowDisabled"
        data-testid="chat-perm-allow"
        @click="allow"
      >
        {{ t('sessions.chatPermAllow') }}
      </van-button>
      <template v-if="props.card.agentSession === true">
        <van-button
          size="small"
          round
          plain
          type="primary"
          :disabled="allowDisabled"
          data-testid="chat-perm-remember"
          @click="remember"
        >
          {{ t('sessions.chatPermRemember') }}
        </van-button>
        <span class="chat-perm__remember-hint" data-testid="chat-perm-remember-hint">
          {{ t('sessions.chatPermRememberHint') }}
        </span>
      </template>
      <van-button size="small" round plain type="danger" :disabled="props.card.deciding" data-testid="chat-perm-deny" @click="denyPlain">
        {{ t('sessions.chatPermDeny') }}
      </van-button>
      <van-button size="small" round plain :disabled="props.card.deciding" data-testid="chat-perm-deny-with-message" @click="denyFormOpen = !denyFormOpen">
        {{ t('sessions.chatPermDenyWithMessage') }}
      </van-button>
    </div>

    <div v-if="isPending && denyFormOpen" class="chat-perm__deny-form" data-testid="chat-perm-deny-form">
      <van-field
        v-model="denyMessage"
        type="textarea"
        rows="2"
        autosize
        maxlength="2000"
        :label="t('decision.messageLabel')"
        :placeholder="t('decision.messagePlaceholder')"
        data-testid="chat-perm-message"
      />
      <label class="chat-perm__interrupt">
        <input v-model="interrupt" type="checkbox" data-testid="chat-perm-interrupt" />
        {{ t('sessions.chatPermInterrupt') }}
      </label>
      <van-button size="small" round plain type="danger" :disabled="props.card.deciding" data-testid="chat-perm-deny-submit" @click="submitDenyWithMessage">
        {{ t('decision.sendDeny') }}
      </van-button>
    </div>
  </article>
</template>

<style lang="scss" scoped>
// 卡片形态与消息气泡同一底盘（白卡 + 描边），左缘色条按状态取语义色：
// pending 主色、approved 绿、denied/timeout 红、handled 灰。
.chat-perm {
  align-self: stretch;
  max-width: 92%;
  padding: var(--sp-2) var(--sp-3);
  border: 1px solid var(--border);
  border-left-width: 3px;
  border-radius: var(--radius-md);
  background: var(--surface);
  box-shadow: var(--shadow-xs);
  font-size: var(--fs-13);

  &--pending {
    border-left-color: var(--accent);
  }

  &--approved {
    border-left-color: var(--success);
  }

  &--denied,
  &--timeout {
    border-left-color: var(--danger);
  }

  &--handled {
    border-left-color: var(--border);
  }

  &__head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    flex-wrap: wrap;
  }

  &__kind {
    flex-shrink: 0;
    // 可读性下限（审查⑬）：辅助文字不小于 12px。
    font-size: var(--fs-12);
    font-weight: 600;
    padding: 1px 7px;
    border-radius: 6px;
    background: var(--accent-tint);
    color: var(--accent-strong);
  }

  &__tool {
    font-weight: 600;
    color: var(--ink-1);
    overflow-wrap: anywhere;
  }

  &__timer {
    margin-left: auto;
  }

  &__decided {
    margin-left: auto;
    font-size: var(--fs-12);
    font-weight: 600;
    white-space: nowrap;

    .chat-perm--approved & {
      color: var(--success);
    }

    .chat-perm--denied &,
    .chat-perm--timeout & {
      color: var(--danger);
    }

    .chat-perm--handled & {
      color: var(--ink-3);
    }
  }

  &__summary {
    margin: var(--sp-1) 0 0;
    color: var(--ink-2);
    overflow-wrap: anywhere;
    word-break: break-word;
  }

  &__content {
    margin: var(--sp-2) 0 0;
    padding: var(--sp-2);
    max-height: 180px;
    overflow: auto;
    border-radius: var(--radius-sm);
    background: var(--surface-2);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    word-break: break-word;
  }

  // 票 27：本机判定高风险——实心红条，比普通提示更醒目。
  &__high-risk {
    margin: var(--sp-2) 0 0;
    padding: var(--sp-1) var(--sp-2);
    border-radius: var(--radius-sm);
    background: var(--danger, #e5484d);
    color: #fff;
    font-size: var(--fs-12);
    font-weight: 700;
  }

  &__warn {
    margin: var(--sp-1) 0 0;
    padding: var(--sp-1) var(--sp-2);
    border-radius: var(--radius-sm);
    background: var(--danger-tint, #fdecec);
    color: var(--danger);
    font-size: var(--fs-12);
    font-weight: 600;
  }

  &__hint {
    margin: var(--sp-1) 0 0;
    font-size: var(--fs-12);
    color: var(--danger);
  }

  // 动作区（票 55，spec 决策 65；审查⑥）：手机上第一行是 [批准][拒绝]
  // [附言拒绝] 三键等宽排满（按已确认的效果图），“本对话内不再询问”与
  // 它的提示放第二行——用 order 重排视觉顺序，DOM（与测试契约）不动；
  // 桌面（≥900px）保持自然的 flex 排布，顺序同样按主行动在前。
  &__actions {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: var(--sp-2);
    align-items: center;
    margin-top: var(--sp-3);

    > [data-testid='chat-perm-allow'] {
      order: 1;
    }

    > [data-testid='chat-perm-deny'] {
      order: 2;
    }

    > [data-testid='chat-perm-deny-with-message'] {
      order: 3;
    }

    > [data-testid='chat-perm-remember'] {
      order: 4;
    }

    > .chat-perm__remember-hint {
      order: 5;
      grid-column: 2 / -1;
    }

    @media (min-width: 900px) {
      display: flex;
      flex-wrap: wrap;
      gap: var(--sp-2);

      > .chat-perm__remember-hint {
        grid-column: auto;
      }
    }
  }

  // 票 28：“高风险操作仍会询问”的说明（跟在“不再询问”按钮后）；
  // 可读性下限（审查⑬）不小于 12px。
  &__remember-hint {
    font-size: var(--fs-12);
    color: var(--ink-3);
  }

  &__deny-form {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    margin-top: var(--sp-2);
    padding-top: var(--sp-2);
    border-top: 1px dashed var(--border);
  }

  &__interrupt {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: var(--fs-12);
    color: var(--ink-2);
    cursor: pointer;

    input {
      accent-color: var(--danger);
    }
  }
}
</style>
