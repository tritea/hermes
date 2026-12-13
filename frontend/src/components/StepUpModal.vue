<script setup lang="ts">
// 云厂商同款的“邮箱安全验证”弹窗（票 26）：全局只挂一次。请求层遇到
// 403 step_up_required / 429 step_up_locked 时由 stores/stepUp 打开它；
// 验证成功后 stores/stepUp 结束等待，client.ts 自动重试原请求一次。
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useStepUpStore } from '@/stores/stepUp'

const { t } = useI18n({ useScope: 'global' })
const store = useStepUpStore()

const code = ref('')
const now = ref(Date.now())
let ticker: number | undefined

// 弹窗打开期间每秒刷新倒计时；关闭就停，避免常驻计时器。
watch(
  () => store.modalOpen,
  (open) => {
    if (ticker !== undefined) {
      window.clearInterval(ticker)
      ticker = undefined
    }
    if (!open) return
    now.value = Date.now()
    ticker = window.setInterval(() => {
      now.value = Date.now()
    }, 250)
  },
)

onBeforeUnmount(() => {
  if (ticker !== undefined) window.clearInterval(ticker)
})

watch(
  () => store.modalOpen,
  (open) => {
    if (open) code.value = ''
  },
)

const cooldownSeconds = computed(() => Math.max(0, Math.ceil((store.cooldownUntil - now.value) / 1000)))
const lockSeconds = computed(() => Math.max(0, Math.ceil((store.lockUntil - now.value) / 1000)))
const locked = computed(() => lockSeconds.value > 0)

const canSend = computed(() => !store.sending && !locked.value && cooldownSeconds.value === 0)
const canVerify = computed(() => !store.verifying && !locked.value && code.value.length === 6)

function send(): void {
  store.sendCode().catch(() => undefined)
}

function verify(): void {
  if (!canVerify.value) return
  store.verify(code.value).catch(() => undefined)
}

function cancel(): void {
  store.cancel()
}

function onShow(show: boolean): void {
  if (!show) cancel()
}
</script>

<template>
  <van-popup
    :show="store.modalOpen"
    position="center"
    round
    :close-on-click-overlay="false"
    class="step-up-modal"
    data-testid="step-up-modal"
    @update:show="onShow"
  >
    <div class="step-up-modal__body">
      <h2 class="step-up-modal__title">{{ t('stepUp.title') }}</h2>

      <p class="step-up-modal__reason">
        {{ locked ? t('stepUp.reasonLocked') : t('stepUp.reason') }}
      </p>

      <p v-if="locked" class="step-up-modal__lock" data-testid="step-up-lock">
        {{ t('stepUp.lockedCountdown', { seconds: lockSeconds }) }}
      </p>

      <template v-if="!locked">
        <div class="step-up-modal__send">
          <van-button
            size="small"
            type="primary"
            plain
            :loading="store.sending"
            :disabled="!canSend"
            data-testid="step-up-send"
            @click="send"
          >
            {{ cooldownSeconds > 0 ? t('stepUp.resendIn', { seconds: cooldownSeconds }) : t('stepUp.sendCode') }}
          </van-button>
        </div>

        <van-field
          v-model="code"
          type="digit"
          maxlength="6"
          :label="t('stepUp.codeLabel')"
          :placeholder="t('stepUp.codePlaceholder')"
          data-testid="step-up-code"
        />

        <p
          v-if="store.errorKey !== '' && store.errorKey !== 'stepUp.lockedError'"
          class="step-up-modal__error"
        >
          {{ t(store.errorKey) }}
        </p>
        <p v-else-if="store.errorText !== ''" class="step-up-modal__error">{{ store.errorText }}</p>

        <div class="step-up-modal__actions">
          <van-button size="small" plain data-testid="step-up-cancel" @click="cancel">
            {{ t('common.cancel') }}
          </van-button>
          <van-button
            size="small"
            type="primary"
            :loading="store.verifying"
            :disabled="!canVerify"
            data-testid="step-up-verify"
            @click="verify"
          >
            {{ t('stepUp.verify') }}
          </van-button>
        </div>
      </template>

      <p v-if="locked && store.errorKey !== ''" class="step-up-modal__error">{{ t(store.errorKey) }}</p>

      <div v-if="locked" class="step-up-modal__actions">
        <van-button size="small" plain data-testid="step-up-cancel" @click="cancel">
          {{ t('common.cancel') }}
        </van-button>
      </div>
    </div>
  </van-popup>
</template>

<style lang="scss" scoped>
.step-up-modal {
  width: min(90vw, 380px);

  &__body {
    padding: var(--sp-4);
  }

  &__title {
    margin: 0 0 var(--sp-2);
    font-size: var(--fs-18);
    color: var(--ink-1);
  }

  &__reason {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-14);
    line-height: 1.6;
    color: var(--ink-2);
  }

  &__lock {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--warn, #d97706);
  }

  &__send {
    margin-bottom: var(--sp-2);
  }

  &__error {
    margin: var(--sp-2) 0 0;
    font-size: var(--fs-13);
    line-height: 1.5;
    color: var(--danger, #dc2626);
  }

  &__actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: var(--sp-4);
  }
}
</style>