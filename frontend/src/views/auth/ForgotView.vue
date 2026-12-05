<script setup lang="ts">
// 找回口令页（api.md 第 5 节 POST /auth/forgot-password）：恒定 202，
// 无论邮箱是否存在提示一致，避免被用来探测邮箱。
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n({ useScope: 'global' })
const auth = useAuthStore()

const email = ref('')
const submitting = ref(false)
const sent = ref(false)

async function submit(): Promise<void> {
  if (submitting.value) return
  if (email.value === '') {
    showToast(t('auth.email'))
    return
  }
  submitting.value = true
  try {
    await auth.requestReset(email.value.trim())
    sent.value = true
    showSuccessToast(t('auth.forgotBtn'))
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
      <h1 class="auth-page__title">{{ t('auth.forgotTitle') }}</h1>
      <van-form v-if="!sent" @submit="submit">
        <div class="auth-fields">
          <van-field
            v-model="email"
            name="email"
            left-icon="manager-o"
            :placeholder="t('auth.email')"
            type="email"
            inputmode="email"
          />
        </div>
        <div class="auth-page__actions">
          <van-button round block type="primary" size="large" native-type="submit" :loading="submitting" data-testid="forgot-submit">
            {{ t('auth.forgotBtn') }}
          </van-button>
          <div class="auth-page__links">
            <router-link to="/login">{{ t('auth.toLogin') }}</router-link>
          </div>
        </div>
      </van-form>
      <p v-else class="auth-page__sent" data-testid="forgot-sent">{{ t('auth.forgotHint') }}</p>
    </div>
  </div>
</template>

<style lang="scss" scoped>
@use '@/styles/auth-page';
</style>
