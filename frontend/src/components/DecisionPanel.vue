<script setup lang="ts">
// 决策操作面板（api.md 第 7 节决策表、system-design 第 7 节“决策操作”）：
// - 同意分两步：第一次点击变“确认同意”，再点才提交；约 3 秒不操作复位；
//   同意不是默认焦点，也不与拒绝相邻（中间隔着交给本机处理）。
// - 拒绝一键；拒绝并附言展开文本框（≤2000 字）；拒绝并停止是独立按钮
//   （仅权限类）；交给本机处理一键，文案说明它只是 Hermes 停止等待。
// - 按请求类型裁剪：question 不给同意（由 QuestionForm 提交答案），
//   question/plan 不给拒绝并停止（契约表未列）。
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DecisionBody } from '@/api/endpoints'
import type { RequestViewKind } from '@/api/requestContent'

const props = withDefaults(
  defineProps<{
    kind: RequestViewKind
    submitting?: boolean
  }>(),
  { submitting: false },
)

const emit = defineEmits<{
  decide: [body: DecisionBody]
}>()

const { t } = useI18n({ useScope: 'global' })

// ARM_RESET_MS 是同意两步的复位时长：几秒不操作就回到未布防状态。
const ARM_RESET_MS = 3000

const armed = ref<boolean>(false)
const showDenyMessage = ref<boolean>(false)
const denyMessage = ref<string>('')

let armTimer: ReturnType<typeof setTimeout> | null = null

// allowVisible 按类型裁剪：question 的“同意”由提交答案表达。
const allowVisible = computed<boolean>(() => props.kind !== 'question')
const interruptVisible = computed<boolean>(() => props.kind === 'permission')

function disarm(): void {
  armed.value = false
  if (armTimer !== null) {
    clearTimeout(armTimer)
    armTimer = null
  }
}

function onAllowClick(): void {
  if (props.submitting) return
  if (!armed.value) {
    armed.value = true
    armTimer = setTimeout(disarm, ARM_RESET_MS)
    return
  }
  disarm()
  emit('decide', { type: 'allow' })
}

function onDenyClick(): void {
  if (props.submitting) return
  emit('decide', { type: 'deny' })
}

function toggleDenyMessage(): void {
  if (props.submitting) return
  showDenyMessage.value = !showDenyMessage.value
}

function sendDenyWithMessage(): void {
  if (props.submitting) return
  const message = denyMessage.value.trim()
  showDenyMessage.value = false
  emit('decide', message === '' ? { type: 'deny' } : { type: 'deny', message })
}

function onDenyInterruptClick(): void {
  if (props.submitting) return
  emit('decide', { type: 'deny', interrupt: true })
}

function onHandbackClick(): void {
  if (props.submitting) return
  emit('decide', { type: 'handback' })
}

// 提交开始后复位布防与附言框，避免下一次进入时带着旧状态。
watch(
  () => props.submitting,
  (submitting) => {
    if (submitting) disarm()
  },
)

onBeforeUnmount(disarm)
</script>

<template>
  <div class="decision-panel" data-testid="decision-panel">
    <div class="decision-panel__row">
      <van-button class="decision-panel__deny" plain type="danger" :disabled="props.submitting" data-testid="deny" @click="onDenyClick">
        {{ t('decision.deny') }}
      </van-button>
      <van-button plain type="danger" :disabled="props.submitting" data-testid="deny-with-message" @click="toggleDenyMessage">
        {{ t('decision.denyWithMessage') }}
      </van-button>
    </div>

    <div v-if="showDenyMessage" class="decision-panel__message" data-testid="deny-message-form">
      <van-field
        v-model="denyMessage"
        type="textarea"
        rows="2"
        autosize
        maxlength="2000"
        show-word-limit
        :label="t('decision.messageLabel')"
        :placeholder="t('decision.messagePlaceholder')"
      />
      <van-button block plain type="danger" :disabled="props.submitting" data-testid="deny-send-message" @click="sendDenyWithMessage">
        {{ t('decision.sendDeny') }}
      </van-button>
    </div>

    <div class="decision-panel__row">
      <van-button v-if="interruptVisible" plain type="danger" :disabled="props.submitting" data-testid="deny-interrupt" @click="onDenyInterruptClick">
        {{ t('decision.denyAndStop') }}
      </van-button>
      <van-button plain :disabled="props.submitting" data-testid="handback" @click="onHandbackClick">
        {{ t('decision.handback') }}
      </van-button>
    </div>
    <p class="decision-panel__handback-hint" data-testid="handback-hint">{{ t('decision.handbackHint') }}</p>

    <div v-if="allowVisible" class="decision-panel__allow-zone">
      <van-button
        :type="armed ? 'danger' : 'primary'"
        round
        block
        :disabled="props.submitting"
        :data-testid="armed ? 'allow-confirm' : 'allow'"
        @click="onAllowClick"
      >
        {{ armed ? t('decision.confirmAllow') : t('decision.allow') }}
      </van-button>
      <p v-if="armed" class="decision-panel__two-step-hint" data-testid="allow-armed-hint">
        {{ t('decision.twoStepHint') }}
      </p>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.decision-panel {
  margin-top: 16px;

  &__row {
    display: flex;
    gap: 10px;
    margin-bottom: 10px;

    .van-button {
      flex: 1;
    }
  }

  &__message {
    margin-bottom: 10px;

    .van-button {
      margin-top: 8px;
    }
  }

  &__handback-hint {
    font-size: 12px;
    color: var(--van-text-color-3, #c8c9cc);
    margin: 0 0 4px;
  }

  // 同意单独成区，与拒绝隔开（不和拒绝相邻，也不是默认焦点）。
  &__allow-zone {
    margin-top: 20px;
    padding-top: 12px;
    border-top: 1px dashed var(--van-border-color, #ebedf0);
  }

  &__two-step-hint {
    text-align: center;
    font-size: 12px;
    color: var(--van-danger-color, #ee0a24);
    margin: 8px 0 0;
  }
}
</style>
