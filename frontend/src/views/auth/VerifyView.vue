<script setup lang="ts">
// 验证码页（api.md 第 5 节 POST /auth/verify-email）：6 位验证码，验证
// 通过直接登录。重发走 POST /auth/resend-code，恒定回应；客户端只做
// 60 秒冷却展示，不以此当安全控制。
import { computed, onBeforeUnmount, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()
const route = useRoute()
const auth = useAuthStore()

const emailFromQuery = route.query.email
const email = ref(typeof emailFromQuery === 'string' ? emailFromQuery : '')
const code = ref('')
const submitting = ref(false)

// 重发冷却：60 秒本地倒计时（api.md 第 5 节：重发间隔 60 秒）。
const RESEND_COOLDOWN_SECONDS = 60
const resendLeft = ref(0)
let resendTimer: ReturnType<typeof setInterval> | null = null

const resendDisabled = computed<boolean>(() => resendLeft.value > 0)
const resendText = computed(() =>
  resendDisabled.value ? t('auth.resendIn', { seconds: resendLeft.value }) : t('auth.resend'),
)

function startCooldown(): void {
  resendLeft.value = RESEND_COOLDOWN_SECONDS
  resendTimer = setInterval(() => {
    resendLeft.value = Math.max(0, resendLeft.value - 1)
    if (resendLeft.value === 0 && resendTimer !== null) {
      clearInterval(resendTimer)
      resendTimer = null
    }
  }, 1000)
}

onBeforeUnmount(() => {
  if (resendTimer !== null) clearInterval(resendTimer)
})

const codeValid = computed<boolean>(() => /^\d{6}$/.test(code.value))

async function submit(): Promise<void> {
  if (submitting.value) return
  if (email.value === '') {
    showToast(t('auth.email'))
    return
  }
  if (!codeValid.value) {
    showToast(t('auth.codeLabel'))
    return
  }
  submitting.value = true
  try {
    await auth.verifyAndSignIn(email.value.trim(), code.value.trim())
    await router.replace('/')
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  } finally {
    submitting.value = false
  }
}

async function resend(): Promise<void> {
  if (resendDisabled.value || email.value === '') return
  try {
    await auth.resendCode(email.value.trim())
    startCooldown()
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}
</script>

<template>
  <div class="auth-page">
    <div class="auth-brand">
      <span class="auth-brand__mark" aria-hidden="true">H</span>
      <span class="auth-brand__name">Hermes</span>
    </div>
    <div class="auth-card">
      <h1 class="auth-page__title">{{ t('auth.verifyTitle') }}</h1>
      <van-form @submit="submit">
        <div class="auth-fields">
          <van-field
            v-model="email"
            name="email"
            left-icon="manager-o"
            :placeholder="t('auth.email')"
            type="email"
            inputmode="email"
          />
          <van-field
            v-model="code"
            name="code"
            left-icon="shield-o"
            :placeholder="t('auth.codeLabel')"
            inputmode="numeric"
            maxlength="6"
            class="tabular"
            data-testid="verify-code"
          />
        </div>
        <p class="auth-page__hint">{{ t('auth.verifyHint', { email: email || '—' }) }}</p>
        <div class="auth-page__actions">
          <van-button round block type="primary" size="large" native-type="submit" :loading="submitting" data-testid="verify-submit">
            {{ t('auth.verifyBtn') }}
          </van-button>
          <van-button block plain round size="small" class="auth-page__secondary" :disabled="resendDisabled" data-testid="verify-resend" @click="resend">
            {{ resendText }}
          </van-button>
          <div class="auth-page__links">
            <router-link to="/login">{{ t('auth.toLogin') }}</router-link>
          </div>
        </div>
      </van-form>
    </div>
  </div>
</template>

<style lang="scss" scoped>
@use '@/styles/auth-page';
</style>
