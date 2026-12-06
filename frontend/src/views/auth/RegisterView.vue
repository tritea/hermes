<script setup lang="ts">
// 注册页（api.md 第 5 节 POST /auth/register）：恒定 202 回应，提交后
// 进验证码页并带上邮箱。口令规则在客户端先行校验（8–128 且不等于邮箱），
// 服务端校验仍是权威。
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { getSetupStatus } from '@/api/endpoints'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()
const auth = useAuthStore()

const email = ref('')
const password = ref('')
const confirm = ref('')
const submitting = ref(false)
// setupHint：注册被拒且服务端尚未初始化时显示“先去初始化”的提示条。
// 状态只在注册失败的错误路径上懒加载，正常访问不多发请求。
const setupHint = ref(false)
const checkingSetup = ref(false)

const passwordValid = computed<boolean>(() => {
  const value = password.value
  if (value.length < 8 || value.length > 128) return false
  return value !== email.value.trim()
})

const mismatch = computed<boolean>(() => confirm.value !== '' && password.value !== confirm.value)

// isRegistrationClosed 收注册闸门的错误码：服务端固定用
// registration_closed；register_closed 是早期约定的别名，一并兼容。
function isRegistrationClosed(err: ApiError): boolean {
  return err.status === 403 && (err.code === 'registration_closed' || err.code === 'register_closed')
}

// setupUninitialized 懒查初始化状态：查不到（网络/解析失败）按已初始化
// 处理，退回原来的错误提示，不误报“请先初始化”。
async function setupUninitialized(): Promise<boolean> {
  if (checkingSetup.value) return false
  checkingSetup.value = true
  try {
    const status = await getSetupStatus()
    return !status.initialized
  } catch {
    return false
  } finally {
    checkingSetup.value = false
  }
}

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
    if (err instanceof ApiError && isRegistrationClosed(err)) {
      setupHint.value = await setupUninitialized()
      if (setupHint.value) return
    }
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
      <div v-if="setupHint" class="setup-banner" role="alert" data-testid="register-setup-banner">
        <span>{{ t('setup.registerHint') }}</span>
        <router-link to="/setup">{{ t('setup.toSetup') }}</router-link>
      </div>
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
            data-testid="register-email"
          />
          <van-field
            v-model="password"
            name="password"
            left-icon="lock"
            :placeholder="t('auth.password')"
            type="password"
            autocomplete="new-password"
            data-testid="register-password"
          />
          <van-field
            v-model="confirm"
            name="confirm"
            left-icon="replay"
            :placeholder="t('auth.confirmPassword')"
            type="password"
            autocomplete="new-password"
            :error-message="mismatch ? t('auth.passwordMismatch') : ''"
            data-testid="register-confirm"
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

// 未初始化提示条：注册被拒时指出下一步（去 /setup），而不是只报一句错误。
.setup-banner {
  display: flex;
  flex-direction: column;
  gap: var(--sp-1);
  margin-bottom: var(--sp-3);
  padding: var(--sp-3);
  border: 1px solid var(--warning);
  border-radius: var(--radius-sm);
  background: var(--warning-tint);
  font-size: var(--fs-13);
  line-height: 1.5;
  color: var(--ink-1);

  a {
    color: var(--accent);
    font-weight: 600;
    text-decoration: none;
  }
}
</style>
