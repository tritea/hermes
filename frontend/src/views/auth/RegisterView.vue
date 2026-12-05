<script setup lang="ts">
// 注册页（api.md 第 5 节 POST /auth/register）：恒定 202 回应，提交后
// 进验证码页并带上邮箱。口令规则在客户端先行校验（8–128 且不等于邮箱），
// 服务端校验仍是权威。
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()
const auth = useAuthStore()

const email = ref('')
const password = ref('')
const confirm = ref('')
const submitting = ref(false)

const passwordValid = computed<boolean>(() => {
  const value = password.value
  if (value.length < 8 || value.length > 128) return false
  return value !== email.value.trim()
})

const mismatch = computed<boolean>(() => confirm.value !== '' && password.value !== confirm.value)

async function submit(): Promise<void> {
  if (submitting.value) return
  if (!passwordValid.value) {
    showToast(t('auth.passwordRule'))
    return
  }
  if (password.value !== confirm.value) {
    showToast(t('auth.passwordMismatch'))
    return
  }
  submitting.value = true
  try {
    await auth.signUp(email.value.trim(), password.value)
    await router.push({ path: '/verify', query: { email: email.value.trim() } })
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  } finally {
    submitting.value = false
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
      <h1 class="auth-page__title">{{ t('auth.registerTitle') }}</h1>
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
          />
          <van-field
            v-model="password"
            name="password"
            left-icon="lock"
            :placeholder="t('auth.password')"
            type="password"
            autocomplete="new-password"
          />
          <van-field
            v-model="confirm"
            name="confirm"
            left-icon="replay"
            :placeholder="t('auth.confirmPassword')"
            type="password"
            autocomplete="new-password"
            :error-message="mismatch ? t('auth.passwordMismatch') : ''"
          />
        </div>
        <p class="auth-page__hint">{{ t('auth.passwordRule') }}</p>
        <div class="auth-page__actions">
          <van-button round block type="primary" size="large" native-type="submit" :loading="submitting" data-testid="register-submit">
            {{ t('auth.registerBtn') }}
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
