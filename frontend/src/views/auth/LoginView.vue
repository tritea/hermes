<script setup lang="ts">
// 登录页（api.md 第 5 节 POST /auth/login）：成功后按 redirect 回跳，
// 默认回收件箱。登录失败的 message 服务端已按语言给出，直接展示。
import { ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()
const route = useRoute()
const auth = useAuthStore()

const email = ref('')
const password = ref('')
const submitting = ref(false)

function redirectTarget(): string {
  const raw = route.query.redirect
  if (typeof raw === 'string' && raw.startsWith('/') && !raw.startsWith('//')) return raw
  return '/'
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
  </div>
</template>

<style lang="scss" scoped>
@use '@/styles/auth-page';
</style>
