<script setup lang="ts">
// 重置口令页（api.md 第 5 节 POST /auth/reset-password）：重置令牌放在
// 邮件链接的片段里（<public_url>/reset-password#token=…），片段不会随
// 请求发给服务器；这里从 route.hash 读出，放进请求体一次性使用。
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

const token = computed<string>(() => {
  // #token=<令牌>；URLSearchParams 能处理片段里的编码字符。
  const hash = route.hash.replace(/^#/, '')
  const params = new URLSearchParams(hash)
  return params.get('token') ?? ''
})

const newPassword = ref('')
const confirm = ref('')
const submitting = ref(false)
const done = ref(false)

const passwordValid = computed<boolean>(() => {
  const value = newPassword.value
  if (value.length < 8 || value.length > 128) return false
  return value !== ''
})

async function submit(): Promise<void> {
  if (submitting.value) return
  if (token.value === '') {
    showToast(t('auth.resetTitle'))
    return
  }
  if (!passwordValid.value) {
    showToast(t('auth.passwordRule'))
    return
  }
  if (newPassword.value !== confirm.value) {
    showToast(t('auth.passwordMismatch'))
    return
  }
  submitting.value = true
  try {
    await auth.resetWithToken(token.value, newPassword.value)
    done.value = true
    showSuccessToast(t('auth.resetSuccess'))
    await router.replace('/login')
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
      <h1 class="auth-page__title">{{ t('auth.resetTitle') }}</h1>
      <van-form @submit="submit">
        <div class="auth-fields">
          <van-field
            v-model="newPassword"
            name="new_password"
            left-icon="lock"
            :placeholder="t('auth.newPassword')"
            type="password"
            autocomplete="new-password"
          />
          <van-field
            v-model="confirm"
            name="confirm"
            left-icon="replay"
            :placeholder="t('auth.confirmNewPassword')"
            type="password"
            autocomplete="new-password"
          />
        </div>
        <p class="auth-page__hint">{{ t('auth.passwordRule') }}</p>
        <div class="auth-page__actions">
          <van-button round block type="primary" size="large" native-type="submit" :loading="submitting" :disabled="token === ''" data-testid="reset-submit">
            {{ t('auth.resetBtn') }}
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
