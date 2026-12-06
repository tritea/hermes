<script setup lang="ts">
// 首次初始化页（票 02，接口契约见票 01）：服务还没有管理员时，凭启动日志
// 里的初始化码创建第一个管理员，并顺带设置注册方式与 SMTP。已初始化时
// 只显示完成态与回登录入口，不再渲染表单。
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ApiError } from '@/api/client'
import { getSetupStatus, submitSetup } from '@/api/endpoints'
import type { SetupInput, SetupSmtpInput } from '@/api/endpoints'
import type { SetupSmtpView } from '@/api/schema'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()
const auth = useAuthStore()

// 与注册页同一条口令规则；服务端校验仍是权威。
const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/

interface SmtpForm {
  host: string
  port: string
  username: string
  password: string
  from: string
  encryption: string
}

function emptySmtpForm(): SmtpForm {
  return { host: '', port: '', username: '', password: '', from: '', encryption: 'starttls' }
}

const statusLoading = ref(true)
const loadFailed = ref(false)
const initialized = ref(false)

const code = ref('')
const email = ref('')
const password = ref('')
const confirm = ref('')
const registrationMode = ref<'open' | 'closed'>('open')
const submitting = ref(false)
const formError = ref('')

const smtpOpen = ref(false)
const smtpConfigured = ref(false)
const smtp = ref<SmtpForm>(emptySmtpForm())
const smtpBaseline = ref<SmtpForm>(emptySmtpForm())

const mismatch = computed<boolean>(() => confirm.value !== '' && password.value !== confirm.value)

const smtpPasswordPlaceholder = computed<string>(() =>
  smtpConfigured.value ? t('setup.smtpPasswordKeep') : t('setup.smtpPassword'),
)

// smtpDirty：与带出的快照逐字段比较。整段没动过就不提交 smtp，
// 服务端保留原有配置（口令留空也走这条路径）。
const smtpDirty = computed<boolean>(() => {
  const current = smtp.value
  const baseline = smtpBaseline.value
  return (
    current.host !== baseline.host ||
    current.port !== baseline.port ||
    current.username !== baseline.username ||
    current.password !== baseline.password ||
    current.from !== baseline.from ||
    current.encryption !== baseline.encryption
  )
})

function prefillSmtp(view?: SetupSmtpView | null): void {
  const next: SmtpForm = {
    host: view?.host ?? '',
    port: view !== undefined && view !== null && view.port > 0 ? String(view.port) : '',
    username: view?.username ?? '',
    // 口令永远不回传；留空表示“不修改”。
    password: '',
    from: view?.from ?? '',
    encryption: view?.encryption !== undefined && view.encryption !== '' ? view.encryption : 'starttls',
  }
  smtp.value = next
  smtpBaseline.value = { ...next }
  smtpConfigured.value = view?.configured ?? false
}

async function loadStatus(): Promise<void> {
  statusLoading.value = true
  loadFailed.value = false
  try {
    const next = await getSetupStatus()
    initialized.value = next.initialized
    if (!next.initialized) {
      registrationMode.value = next.registration_mode_default === 'closed' ? 'closed' : 'open'
      prefillSmtp(next.smtp)
    }
  } catch {
    loadFailed.value = true
  } finally {
    statusLoading.value = false
  }
}

onMounted(() => {
  loadStatus().catch(() => undefined)
})

// validate 按界面顺序返回第一条错误；没有错误返回空串。
function validate(): string {
  if (code.value.trim() === '') return t('setup.codeRequired')
  const normalizedEmail = email.value.trim()
  if (normalizedEmail === '') return t('setup.emailRequired')
  if (!EMAIL_RE.test(normalizedEmail)) return t('setup.emailInvalid')
  if (password.value.length < 8 || password.value.length > 128) return t('auth.passwordRule')
  if (password.value === normalizedEmail) return t('auth.passwordRule')
  if (password.value !== confirm.value) return t('auth.passwordMismatch')
  if (smtpDirty.value) {
    if (smtp.value.host.trim() === '') return t('setup.smtpHostRequired')
    if (smtp.value.from.trim() === '') return t('setup.smtpFromRequired')
    const port = Number(smtp.value.port.trim())
    if (!Number.isInteger(port) || port < 1 || port > 65535) return t('setup.smtpPortInvalid')
  }
  return ''
}

function buildRequest(): SetupInput {
  const request: SetupInput = {
    code: code.value.trim(),
    email: email.value.trim(),
    password: password.value,
    registration_mode: registrationMode.value,
  }
  if (smtpDirty.value) {
    const smtpInput: SetupSmtpInput = {
      host: smtp.value.host.trim(),
      port: Number(smtp.value.port.trim()),
      username: smtp.value.username.trim(),
      password: smtp.value.password,
      from: smtp.value.from.trim(),
      encryption: smtp.value.encryption,
    }
    request.smtp = smtpInput
  }
  return request
}

function handleSubmitError(err: unknown): void {
  if (err instanceof ApiError) {
    if (err.code === 'invalid_setup_code') {
      formError.value = t('setup.invalidCode')
      return
    }
    if (err.code === 'already_initialized') {
      // 服务端已经初始化（可能是另一个标签页/实例先完成）：切到完成态。
      initialized.value = true
      formError.value = ''
      return
    }
    formError.value = err.message
    return
  }
  formError.value = t('common.loadFailed')
}

async function submit(): Promise<void> {
  if (submitting.value) return
  formError.value = ''
  const error = validate()
  if (error !== '') {
    formError.value = error
    return
  }
  submitting.value = true
  try {
    const issued = await submitSetup(buildRequest())
    auth.completeSetup(issued)
    await router.replace('/')
  } catch (err) {
    handleSubmitError(err)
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

    <div v-if="statusLoading" class="auth-card setup-card">
      <van-loading vertical data-testid="setup-loading">{{ t('common.loading') }}</van-loading>
    </div>

    <div v-else-if="loadFailed" class="auth-card setup-card">
      <h1 class="auth-page__title">{{ t('setup.title') }}</h1>
      <p class="setup-error" role="alert" data-testid="setup-load-error">{{ t('setup.loadFailed') }}</p>
      <div class="auth-page__actions">
        <van-button round block type="primary" size="large" data-testid="setup-retry" @click="loadStatus">
          {{ t('common.retry') }}
        </van-button>
        <div class="auth-page__links">
          <router-link to="/login">{{ t('setup.toLogin') }}</router-link>
        </div>
      </div>
    </div>

    <div v-else-if="initialized" class="auth-card setup-card">
      <h1 class="auth-page__title">{{ t('setup.doneTitle') }}</h1>
      <p class="auth-page__sent" data-testid="setup-done">{{ t('setup.doneBody') }}</p>
      <div class="auth-page__actions">
        <router-link class="setup-done__login" to="/login" data-testid="setup-done-login">
          {{ t('setup.toLogin') }}
        </router-link>
      </div>
    </div>

    <div v-else class="auth-card setup-card">
      <h1 class="auth-page__title">{{ t('setup.title') }}</h1>
      <p class="setup-subtitle">{{ t('setup.subtitle') }}</p>

      <van-form @submit="submit">
        <div class="auth-fields">
          <van-field
            v-model="code"
            name="code"
            left-icon="shield-o"
            :placeholder="t('setup.code')"
            autocomplete="one-time-code"
            data-testid="setup-code"
          />
          <van-field
            v-model="email"
            name="email"
            left-icon="manager-o"
            :placeholder="t('auth.email')"
            type="email"
            inputmode="email"
            autocomplete="email"
            data-testid="setup-email"
          />
          <van-field
            v-model="password"
            name="password"
            left-icon="lock"
            :placeholder="t('auth.password')"
            type="password"
            autocomplete="new-password"
            data-testid="setup-password"
          />
          <van-field
            v-model="confirm"
            name="confirm"
            left-icon="replay"
            :placeholder="t('auth.confirmPassword')"
            type="password"
            autocomplete="new-password"
            :error-message="mismatch ? t('auth.passwordMismatch') : ''"
            data-testid="setup-confirm"
          />
        </div>
        <p class="auth-page__hint">{{ t('setup.codeHint') }}</p>
        <p class="auth-page__hint">{{ t('auth.passwordRule') }}</p>

        <div class="setup-choice">
          <span class="setup-choice__label">{{ t('setup.registrationMode') }}</span>
          <van-radio-group v-model="registrationMode" direction="horizontal" data-testid="setup-registration">
            <van-radio name="open" data-testid="setup-registration-open">{{ t('setup.registrationOpen') }}</van-radio>
            <van-radio name="closed" data-testid="setup-registration-closed">{{ t('setup.registrationClosed') }}</van-radio>
          </van-radio-group>
        </div>
        <p class="auth-page__hint">{{ t('setup.registrationHint') }}</p>

        <section class="setup-smtp">
          <button
            type="button"
            class="setup-smtp__head"
            :aria-expanded="smtpOpen"
            data-testid="setup-smtp-toggle"
            @click="smtpOpen = !smtpOpen"
          >
            <span class="setup-smtp__title">{{ t('setup.smtpTitle') }}</span>
            <span class="setup-smtp__action">
              {{ smtpOpen ? t('request.collapse') : t('request.expand') }}
              <van-icon :name="smtpOpen ? 'arrow-up' : 'arrow-down'" />
            </span>
          </button>
          <div v-show="smtpOpen" class="setup-smtp__body">
            <p class="auth-page__hint">{{ t('setup.smtpHint') }}</p>
            <div class="auth-fields">
              <van-field
                v-model="smtp.host"
                name="smtp_host"
                :placeholder="t('setup.smtpHost')"
                autocomplete="off"
                data-testid="setup-smtp-host"
              />
              <van-field
                v-model="smtp.port"
                name="smtp_port"
                type="digit"
                inputmode="numeric"
                :placeholder="t('setup.smtpPort')"
                data-testid="setup-smtp-port"
              />
              <van-field
                v-model="smtp.username"
                name="smtp_username"
                :placeholder="t('setup.smtpUsername')"
                autocomplete="off"
                data-testid="setup-smtp-username"
              />
              <van-field
                v-model="smtp.password"
                name="smtp_password"
                type="password"
                :placeholder="smtpPasswordPlaceholder"
                autocomplete="new-password"
                data-testid="setup-smtp-password"
              />
              <van-field
                v-model="smtp.from"
                name="smtp_from"
                :placeholder="t('setup.smtpFrom')"
                autocomplete="off"
                data-testid="setup-smtp-from"
              />
            </div>
            <div class="setup-choice">
              <span class="setup-choice__label">{{ t('setup.encryption') }}</span>
              <van-radio-group v-model="smtp.encryption" direction="horizontal" data-testid="setup-smtp-encryption">
                <van-radio name="none">{{ t('setup.encryptionNone') }}</van-radio>
                <van-radio name="starttls">{{ t('setup.encryptionStarttls') }}</van-radio>
                <van-radio name="smtps">{{ t('setup.encryptionSmtps') }}</van-radio>
              </van-radio-group>
            </div>
          </div>
        </section>

        <p v-if="formError !== ''" class="setup-error" role="alert" data-testid="setup-error">{{ formError }}</p>

        <div class="auth-page__actions">
          <van-button
            round
            block
            type="primary"
            size="large"
            native-type="submit"
            :loading="submitting"
            data-testid="setup-submit"
          >
            {{ t('setup.submit') }}
          </van-button>
          <div class="auth-page__links">
            <router-link to="/login">{{ t('setup.toLogin') }}</router-link>
          </div>
        </div>
      </van-form>
    </div>
  </div>
</template>

<style lang="scss" scoped>
@use '@/styles/auth-page';

// 初始化表单比登录卡略宽：SMTP 一行一个字段，24rem 会显局促。
.setup-card {
  max-width: 28rem;
}

.setup-subtitle {
  margin: calc(var(--sp-3) * -1) 0 var(--sp-4);
  font-size: var(--fs-12);
  line-height: 1.6;
  color: var(--ink-3);
  text-align: center;
}

.setup-choice {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  margin-top: var(--sp-3);
  padding: var(--sp-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-2);

  &__label {
    font-size: var(--fs-13);
    font-weight: 600;
    color: var(--ink-2);
  }
}

.setup-smtp {
  margin-top: var(--sp-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  overflow: hidden;

  &__head {
    display: flex;
    justify-content: space-between;
    align-items: center;
    width: 100%;
    padding: 10px 12px;
    border: none;
    background: var(--surface);
    font-size: var(--fs-13);
    cursor: pointer;

    &:active {
      background: var(--surface-2);
    }
  }

  &__title {
    color: var(--ink-1);
    font-weight: 600;
  }

  &__action {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    color: var(--accent);
    font-size: var(--fs-12);
  }

  &__body {
    padding: var(--sp-2) var(--sp-3) var(--sp-3);
    border-top: 1px solid var(--border);
    background: var(--surface-2);
  }
}

.setup-error {
  margin: var(--sp-3) 0 0;
  padding: var(--sp-2) var(--sp-3);
  border: 1px solid var(--danger);
  border-radius: var(--radius-sm);
  background: var(--danger-tint);
  color: var(--danger-strong);
  font-size: var(--fs-13);
  line-height: 1.5;
}

.setup-done__login {
  display: block;
  text-align: center;
  font-size: var(--fs-14);
  font-weight: 600;
  color: var(--accent);
  text-decoration: none;
}
</style>