<script setup lang="ts">
// 登录页（api.md 第 5 节 POST /auth/login）：成功后按 redirect 回跳，
// 默认回收件箱。登录失败的 message 服务端已按语言给出，直接展示。
//
// 异地登录（票 25）：登录回应 403 region_verification_required 时平滑
// 切到“异地登录验证”步骤——白话说明地区变化与“验证后其他设备全部下线”，
// 输入邮箱验证码；60 秒倒计时重发；被锁定时显示倒计时。验证成功后按普通
// 登录同一条路径入账令牌并继续回跳。
import { computed, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { regionChallengeMetaSchema } from '@/api/schema'
import type { RegionChallengeMeta } from '@/api/schema'
import { resendRegionCode } from '@/api/endpoints'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()
const route = useRoute()
const auth = useAuthStore()

const email = ref('')
const password = ref('')
const submitting = ref(false)

// —— 异地登录验证状态（票 25） ——
const stage = ref<'login' | 'region'>('login')
const challenge = ref<RegionChallengeMeta | null>(null)
const regionCode = ref('')
const verifying = ref(false)
const resending = ref(false)
// 重发冷却与锁定都用秒级倒计时展示；两个计数共用一个计时器。
const resendSeconds = ref(0)
const lockedSeconds = ref(0)
let countdown: ReturnType<typeof setInterval> | null = null

const regionHint = computed(() => {
  const current = challenge.value
  if (current === null) return ''
  if (current.from_region === '') return t('auth.regionHintFirst', { to: current.to_region })
  return t('auth.regionHint', { from: current.from_region, to: current.to_region })
})

function ensureCountdown(): void {
  if (countdown !== null) return
  countdown = setInterval(() => {
    if (resendSeconds.value > 0) resendSeconds.value -= 1
    if (lockedSeconds.value > 0) lockedSeconds.value -= 1
    if (resendSeconds.value <= 0 && lockedSeconds.value <= 0) stopCountdown()
  }, 1000)
}

function stopCountdown(): void {
  if (countdown !== null) {
    clearInterval(countdown)
    countdown = null
  }
}

function redirectTarget(): string {
  const raw = route.query.redirect
  if (typeof raw === 'string' && raw.startsWith('/') && !raw.startsWith('//')) return raw
  return '/'
}

// enterRegion 切到验证步骤：冷却从服务端给的 cooldown_seconds 起算。
function enterRegion(meta: RegionChallengeMeta): void {
  challenge.value = meta
  regionCode.value = ''
  resendSeconds.value = Math.max(0, Math.floor(meta.cooldown_seconds))
  lockedSeconds.value = 0
  stage.value = 'region'
  if (resendSeconds.value > 0) ensureCountdown()
}

function backToLogin(): void {
  stopCountdown()
  stage.value = 'login'
  challenge.value = null
  regionCode.value = ''
  resendSeconds.value = 0
  lockedSeconds.value = 0
}

async function submit(): Promise<void> {
  if (submitting.value) return
  if (email.value === '' || password.value === '') {
    showToast(t('auth.fillRequired'))
    return
  }
  submitting.value = true
  try {
    await auth.signIn(email.value.trim(), password.value)
    await router.replace(redirectTarget())
  } catch (err) {
    if (err instanceof ApiError) {
      if (err.code === 'region_verification_required') {
        const parsed = regionChallengeMetaSchema.safeParse(err.meta)
        if (parsed.success) {
          enterRegion(parsed.data)
          return
        }
      }
      if (err.code === 'region_locked') {
        showToast(t('auth.regionLocked', { seconds: err.retryAfter ?? 0 }))
        return
      }
      showToast(err.message)
      return
    }
    showToast(t('common.loadFailed'))
  } finally {
    submitting.value = false
  }
}

async function submitRegion(): Promise<void> {
  const current = challenge.value
  if (current === null || verifying.value) return
  if (!/^\d{6}$/.test(regionCode.value)) {
    showToast(t('auth.regionCodeRequired'))
    return
  }
  verifying.value = true
  try {
    await auth.verifyRegionAndSignIn(current.challenge_token, regionCode.value)
    await router.replace(redirectTarget())
  } catch (err) {
    if (err instanceof ApiError) {
      if (err.code === 'region_locked') {
        lockedSeconds.value = Math.max(0, Math.floor(err.retryAfter ?? 0))
        ensureCountdown()
        showToast(t('auth.regionLocked', { seconds: lockedSeconds.value }))
        return
      }
      if (err.code === 'rate_limited') {
        resendSeconds.value = Math.max(resendSeconds.value, Math.floor(err.retryAfter ?? 0))
        ensureCountdown()
        showToast(err.message)
        return
      }
      showToast(err.message)
      return
    }
    showToast(t('common.loadFailed'))
  } finally {
    verifying.value = false
  }
}

async function resend(): Promise<void> {
  const current = challenge.value
  if (current === null || resending.value || resendSeconds.value > 0 || lockedSeconds.value > 0) return
  resending.value = true
  try {
    await resendRegionCode(current.challenge_token)
    resendSeconds.value = Math.max(1, Math.floor(current.cooldown_seconds))
    ensureCountdown()
    showToast(t('auth.regionCodeSent'))
  } catch (err) {
    if (err instanceof ApiError) {
      if (err.code === 'region_locked') {
        lockedSeconds.value = Math.max(0, Math.floor(err.retryAfter ?? 0))
        ensureCountdown()
      } else if (err.code === 'rate_limited' && err.retryAfter !== null) {
        resendSeconds.value = Math.max(1, Math.floor(err.retryAfter))
        ensureCountdown()
      }
      showToast(err.message)
      return
    }
    showToast(t('common.loadFailed'))
  } finally {
    resending.value = false
  }
}

onUnmounted(stopCountdown)
</script>

<template>
  <div class="auth-page">
    <div class="auth-brand">
      <span class="auth-brand__mark" aria-hidden="true">H</span>
      <span class="auth-brand__name">Hermes</span>
    </div>
    <div v-if="stage === 'login'" class="auth-card">
      <h1 class="auth-page__title">{{ t('auth.loginTitle') }}</h1>
      <van-form @submit="submit">
        <div class="auth-fields">
          <van-field
            v-model="email"
            name="email"
            left-icon="manager-o"
            :placeholder="t('auth.email')"
            type="email"
            inputmode="email"
            autocomplete="email"
            data-testid="login-email"
          />
          <van-field
            v-model="password"
            name="password"
            left-icon="lock"
            :placeholder="t('auth.password')"
            type="password"
            autocomplete="current-password"
            data-testid="login-password"
          />
        </div>
        <div class="auth-page__actions">
          <van-button round block type="primary" size="large" native-type="submit" :loading="submitting" data-testid="login-submit">
            {{ t('auth.loginBtn') }}
          </van-button>
          <div class="auth-page__links">
            <router-link to="/register">{{ t('auth.toRegister') }}</router-link>
            <router-link to="/forgot">{{ t('auth.toForgot') }}</router-link>
          </div>
        </div>
      </van-form>
    </div>
    <div v-else class="auth-card" data-testid="region-step">
      <h1 class="auth-page__title">{{ t('auth.regionTitle') }}</h1>
      <p class="auth-page__hint" data-testid="region-hint">{{ regionHint }}</p>
      <p class="auth-page__hint" data-testid="region-note">{{ t('auth.regionNote') }}</p>
      <van-form @submit="submitRegion">
        <div class="auth-fields">
          <van-field
            v-model="regionCode"
            name="region-code"
            left-icon="shield-o"
            :placeholder="t('auth.regionCodeLabel')"
            type="digit"
            inputmode="numeric"
            maxlength="6"
            data-testid="region-code"
          />
        </div>
        <p v-if="lockedSeconds > 0" class="auth-page__locked" data-testid="region-locked">
          {{ t('auth.regionLocked', { seconds: lockedSeconds }) }}
        </p>
        <div class="auth-page__actions">
          <van-button
            round
            block
            type="primary"
            size="large"
            native-type="submit"
            :loading="verifying"
            :disabled="lockedSeconds > 0"
            data-testid="region-submit"
          >
            {{ t('auth.regionVerifyBtn') }}
          </van-button>
          <van-button
            round
            block
            plain
            size="large"
            :loading="resending"
            :disabled="resendSeconds > 0 || lockedSeconds > 0"
            data-testid="region-resend"
            @click="resend"
          >
            {{ resendSeconds > 0 ? t('auth.regionResendIn', { seconds: resendSeconds }) : t('auth.regionResend') }}
          </van-button>
          <van-button round block plain size="large" data-testid="region-back" @click="backToLogin">
            {{ t('auth.regionBack') }}
          </van-button>
        </div>
      </van-form>
    </div>
  </div>
</template>

<style lang="scss" scoped>
@use '@/styles/auth-page';
</style>