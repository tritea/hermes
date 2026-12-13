<script setup lang="ts">
// 决策操作面板（api.md 第 7 节决策表、system-design 第 7 节“决策操作”）：
// - 同意分两步：第一次点击变“确认同意”，再点才提交；约 3 秒不操作复位；
//   同意不是默认焦点，也不与拒绝相邻（中间隔着交给本机处理的说明）。
// - 拒绝一键；拒绝并附言展开文本框（≤2000 字）；拒绝并停止是独立按钮
//   （仅权限类）；交给本机处理一键，文案说明它只是 Hermes 停止等待。
// - 按请求类型裁剪：question 不给同意（由 QuestionForm 提交答案），
//   question/plan 不给拒绝并停止（契约表未列）。
// 视觉：拒绝是安静的描边按钮；同意单独成区、主色实心大按钮；布防后
// 变“确认同意”并转实心警示红。
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DecisionBody } from '@/api/endpoints'
import type { RequestViewKind } from '@/api/requestContent'

const props = withDefaults(
  defineProps<{
    kind: RequestViewKind
    submitting?: boolean
    rejectTemplates?: string[]
    // 票 28：显示“本对话内不再询问”（仅远程会话的权限请求；提问与计划
    // 审批不显示）。点击 = allow + remember_tool。
    rememberVisible?: boolean
  }>(),
  { submitting: false, rejectTemplates: () => [], rememberVisible: false },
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
const messageField = ref<{ focus: () => void } | null>(null)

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

// 票 28：本对话内不再询问——一次 allow（已配对时页面照常自动签名），
// 附带 remember_tool；高风险操作仍会询问。
function onRememberClick(): void {
  if (props.submitting) return
  disarm()
  emit('decide', { type: 'allow', remember_tool: true })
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

// fillTemplate 把一条快捷文案填进附言框（票 P2-04）：点中后仍可编辑。
function fillTemplate(text: string): void {
  denyMessage.value = text
}

// focusDenyMessage 展开附言框并聚焦（快捷键 E）：已展开时只聚焦。
async function focusDenyMessage(): Promise<void> {
  if (props.submitting) return
  showDenyMessage.value = true
  await nextTick()
  messageField.value?.focus()
}

defineExpose({ focusDenyMessage })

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
      <!-- 快捷文案（票 P2-04）：点一条填入附言框，可再改。 -->
      <div v-if="props.rejectTemplates.length > 0" class="decision-panel__templates" data-testid="reject-templates">
        <button
          v-for="(template, index) in props.rejectTemplates"
          :key="index"
          type="button"
          class="decision-panel__template"
          data-testid="reject-template"
          @click="fillTemplate(template)"
        >
          {{ template }}
        </button>
      </div>
      <van-field
        ref="messageField"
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
      <van-button v-if="interruptVisible" plain :disabled="props.submitting" data-testid="deny-interrupt" @click="onDenyInterruptClick">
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
        size="large"
        :disabled="props.submitting"
        :data-testid="armed ? 'allow-confirm' : 'allow'"
        @click="onAllowClick"
      >
        {{ armed ? t('decision.confirmAllow') : t('decision.allow') }}
      </van-button>
      <p v-if="armed" class="decision-panel__two-step-hint" data-testid="allow-armed-hint">
        {{ t('decision.twoStepHint') }}
      </p>
      <!-- 票 28：次级放行动作——本对话内同工具的黄色/绿色调用不再询问。 -->
      <div v-if="props.rememberVisible" class="decision-panel__remember">
        <van-button
          plain
          round
          size="small"
          type="primary"
          :disabled="props.submitting"
          data-testid="remember-this-conversation"
          @click="onRememberClick"
        >
          {{ t('sessions.chatPermRemember') }}
        </van-button>
        <span class="decision-panel__remember-hint">{{ t('sessions.chatPermRememberHint') }}</span>
      </div>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.decision-panel {
  margin-top: var(--sp-4);

  &__row {
    display: flex;
    gap: var(--sp-2);
    margin-bottom: var(--sp-2);

    .van-button {
      flex: 1;
      font-weight: 500;
    }

    // 拒绝一排用暖红描边；“拒绝并停止/交给本机处理”一排用中性描边。
    &:first-of-type .van-button--danger {
      --van-button-plain-danger-background: var(--danger-tint);
    }

    &:last-of-type {
      margin-bottom: var(--sp-1);

      .van-button {
        color: var(--ink-2);
        border-color: var(--border-strong);
      }
    }
  }

  &__message {
    margin-bottom: var(--sp-2);

    .van-button {
      margin-top: var(--sp-2);
    }
  }

  // 快捷文案标签：点一条填入附言框。
  &__templates {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    margin-bottom: var(--sp-2);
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

  &__handback-hint {
    font-size: var(--fs-12);
    line-height: 1.5;
    color: var(--ink-3);
    margin: 0 0 var(--sp-2);
  }

  // 同意单独成区，与拒绝隔开（不和拒绝相邻，也不是默认焦点）。
  &__allow-zone {
    margin-top: var(--sp-5);
    padding-top: var(--sp-4);
    border-top: 1px dashed var(--border-strong);
  }

  &__two-step-hint {
    text-align: center;
    font-size: var(--fs-12);
    color: var(--danger);
    font-weight: 500;
    margin: var(--sp-2) 0 0;
  }

  &__remember {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--sp-2);
    margin-top: var(--sp-3);
  }

  &__remember-hint {
    font-size: var(--fs-11);
    color: var(--ink-3);
  }
}
</style>
