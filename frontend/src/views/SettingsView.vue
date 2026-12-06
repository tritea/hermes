<script setup lang="ts">
// 设置页（system-design 第 7 节 /settings）：通知渠道开关（api.md 第 10
// 节 PATCH /settings）、浏览器推送登记（Service Worker 订阅）、修改口令、
// 语言切换、退出登录。推送未配置（服务端 404）或浏览器不支持时优雅降级：
// 提示一句，不报错。
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast, showConfirmDialog, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { getSettings, patchSettings } from '@/api/endpoints'
import type { UserSettings } from '@/api/schema'
import { disablePush, enablePush } from '@/push/enroll'
import type { PushEnrollState } from '@/push/enroll'
import { locales, persistLocale } from '@/i18n'
import type { Locale } from '@/i18n'
import AppHeader from '@/components/AppHeader.vue'
import { useAuthStore } from '@/stores/auth'
import { useRequestsStore } from '@/stores/requests'
import { useNoticesStore } from '@/stores/notices'
import { useRealtimeStore } from '@/stores/realtime'
import { stopRealtime } from '@/realtime/wiring'

const { t, locale } = useI18n({ useScope: 'global' })
const router = useRouter()
const auth = useAuthStore()

// —— 通知渠道（api.md 第 10 节）：开关即部分更新，失败回滚 ——
const settings = ref<UserSettings | null>(null)
const channelBusy = ref(false)

onMounted(() => {
  getSettings()
    .then((row) => {
      settings.value = row
    })
    .catch(() => undefined) // 读取失败保留 null：开关渲染为关闭
})

async function toggleChannel(kind: 'notify_email' | 'notify_push', on: boolean): Promise<void> {
  if (channelBusy.value) return
  const previous = settings.value
  // 本地先行：界面立即反馈；推送登记失败或接口失败时回滚。
  settings.value = previous ? { ...previous, [kind]: on } : previous
  channelBusy.value = true
  try {
    if (kind === 'notify_push' && on) {
      const state = await enablePush()
      if (state !== 'enabled') {
        settings.value = previous
        showToast(t(state === 'unavailable' ? 'settings.pushUnavailable' : 'settings.pushUnsupported'))
        return
      }
    }
    if (kind === 'notify_push' && !on) {
      await disablePush()
    }
    settings.value = await patchSettings({ [kind]: on })
  } catch (err) {
    settings.value = previous
    showToast(err instanceof ApiError ? err.message : t('settings.channelFailed'))
  } finally {
    channelBusy.value = false
  }
}

function onEmailChange(value: boolean | number | string): void {
  toggleChannel('notify_email', value === true).catch(() => undefined)
}

function onPushChange(value: boolean | number | string): void {
  toggleChannel('notify_push', value === true).catch(() => undefined)
}

const emailOn = computed(() => settings.value?.notify_email ?? false)
const pushOn = computed(() => settings.value?.notify_push ?? false)

// —— 等待参数（api.md 第 10 节 PATCH /settings 的数值字段）：输入即存，
// 空值跳过（null 表示“未改动”，不是“清零”）——
const numberFields = [
  { key: 'grace_seconds', min: 0, max: 120, labelKey: 'settings.graceSeconds', unitKey: 'settings.unitSeconds' },
  { key: 'wait_seconds', min: 10, max: 540, labelKey: 'settings.waitSeconds', unitKey: 'settings.unitSeconds' },
  { key: 'followup_seconds', min: 0, max: 300, labelKey: 'settings.followupSeconds', unitKey: 'settings.unitSeconds' },
  { key: 'notify_hourly_cap', min: 10, max: 200, labelKey: 'settings.notifyHourlyCap', unitKey: 'settings.unitPerHour' },
] as const

const numberValues = ref<Record<string, string>>({})

watch(
  settings,
  (row) => {
    if (!row) return
    for (const f of numberFields) {
      const v = (row as unknown as Record<string, number | null>)[f.key]
      numberValues.value[f.key] = v === null || v === undefined ? '' : String(v)
    }
  },
  { immediate: true },
)

const numberBusy = ref(false)

async function saveNumberField(key: string, min: number, max: number): Promise<void> {
  if (numberBusy.value) return
  const raw = numberValues.value[key]?.trim() ?? ''
  if (raw === '') return // 空输入不提交
  const n = Number(raw)
  if (!Number.isInteger(n) || n < min || n > max) {
    showToast(t('settings.rangeInvalid', { min, max }))
    return
  }
  const previous = settings.value
  numberBusy.value = true
  try {
    settings.value = await patchSettings({ [key]: n })
    showSuccessToast(t('settings.saved'))
  } catch (err) {
    settings.value = previous
    showToast(err instanceof ApiError ? err.message : t('settings.changeFailed'))
  } finally {
    numberBusy.value = false
  }
}

// —— 修改口令（api.md 第 5 节 POST /auth/change-password，其它登录全部下线） ——
const currentPassword = ref('')
const newPassword = ref('')
const confirmNew = ref('')
const changing = ref(false)

const newPasswordValid = computed(
  () => newPassword.value.length >= 8 && newPassword.value.length <= 128 && newPassword.value !== auth.user?.email,
)

async function changePassword(): Promise<void> {
  if (changing.value) return
  if (!newPasswordValid.value) {
    showToast(t('auth.passwordRule'))
    return
  }
  if (newPassword.value !== confirmNew.value) {
    showToast(t('auth.passwordMismatch'))
    return
  }
  changing.value = true
  try {
    await auth.changePassword(currentPassword.value, newPassword.value)
    showSuccessToast(t('settings.changeSuccess'))
    currentPassword.value = ''
    newPassword.value = ''
    confirmNew.value = ''
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('settings.changeFailed'))
  } finally {
    changing.value = false
  }
}

// —— 语言：全局 locale 即 useI18n({useScope:'global'}) 的 locale ref ——
function onLocaleChange(value: string | number): void {
  const next: Locale = value === 'en-US' ? 'en-US' : 'zh-CN'
  locale.value = persistLocale(next)
}

const localeValue = computed<Locale>(() => (locale.value === 'en-US' ? 'en-US' : 'zh-CN'))

// —— 退出登录：停实时循环、清 store 与凭证、回登录页 ——
const signingOut = ref(false)

async function signOut(): Promise<void> {
  try {
    await showConfirmDialog({
      title: t('settings.logout'),
      message: t('settings.logoutConfirm'),
      confirmButtonText: t('common.confirm'),
      cancelButtonText: t('common.cancel'),
    })
  } catch {
    return // 用户取消
  }
  signingOut.value = true
  try {
    stopRealtime()
    await auth.signOut()
    useRequestsStore().$reset()
    useNoticesStore().reset()
    useRealtimeStore().reset()
    await router.replace('/login')
  } finally {
    signingOut.value = false
  }
}
</script>

<template>
  <div class="settings-page">
    <AppHeader :title="t('settings.title')" />

    <div class="settings-page__body">
      <div class="settings-page__section">
        <h2 class="section-title">{{ t('settings.account') }}</h2>
        <van-cell-group inset>
          <!-- 邮箱放 label 行：value 槽在窄屏被压到 40/60 分栏，长邮箱
               会折行两行；label 占整行宽，长邮箱按字符断行不再溢出。 -->
          <van-cell :title="t('auth.email')" data-testid="settings-email">
            <template #label>
              <span class="settings-page__email">{{ auth.user?.email ?? '—' }}</span>
            </template>
          </van-cell>
          <van-cell :title="t('admin.title')" :value="auth.user?.role ?? '—'" :to="auth.user?.role === 'admin' ? '/admin' : undefined" is-link />
        </van-cell-group>
      </div>

      <div class="settings-page__section">
        <h2 class="section-title">{{ t('settings.changePassword') }}</h2>
        <van-form @submit="changePassword">
          <van-cell-group inset>
            <van-field v-model="currentPassword" type="password" :label="t('settings.currentPassword')" autocomplete="current-password" required />
            <van-field v-model="newPassword" type="password" :label="t('settings.newPassword')" autocomplete="new-password" required />
            <van-field v-model="confirmNew" type="password" :label="t('settings.confirmNewPassword')" autocomplete="new-password" required />
          </van-cell-group>
          <div class="settings-page__actions">
            <van-button round type="primary" size="small" native-type="submit" :loading="changing" data-testid="change-password">
              {{ t('settings.changeBtn') }}
            </van-button>
          </div>
        </van-form>
      </div>

      <div class="settings-page__section">
        <h2 class="section-title">{{ t('settings.language') }}</h2>
        <van-cell-group inset>
          <van-cell :title="t('settings.language')">
            <template #value>
              <van-radio-group :model-value="localeValue" direction="horizontal" @update:model-value="onLocaleChange">
                <van-radio v-for="item in locales" :key="item" :name="item" data-testid="locale-option">
                  {{ item === 'zh-CN' ? t('settings.langZh') : t('settings.langEn') }}
                </van-radio>
              </van-radio-group>
            </template>
          </van-cell>
        </van-cell-group>
      </div>

      <div class="settings-page__section">
        <h2 class="section-title">{{ t('settings.channels') }}</h2>
        <van-cell-group inset>
          <van-cell :title="t('settings.emailChannel')" :label="t('settings.emailChannelHint')">
            <template #right-icon>
              <van-switch
                size="20"
                :model-value="emailOn"
                :disabled="channelBusy"
                data-testid="settings-email-toggle"
                @update:model-value="onEmailChange"
              />
            </template>
          </van-cell>
          <van-cell :title="t('settings.pushChannel')" :label="t('settings.pushChannelHint')">
            <template #right-icon>
              <van-switch
                size="20"
                :model-value="pushOn"
                :disabled="channelBusy"
                data-testid="settings-push-toggle"
                @update:model-value="onPushChange"
              />
            </template>
          </van-cell>
        </van-cell-group>
      </div>

      <div class="settings-page__section">
        <h2 class="section-title">{{ t('settings.timing') }}</h2>
        <van-cell-group inset>
          <van-field
            v-for="f in numberFields"
            :key="f.key"
            :label="t(f.labelKey)"
            type="digit"
            inputmode="numeric"
            :model-value="numberValues[f.key]"
            :placeholder="t(f.unitKey)"
            :data-testid="`settings-${f.key}`"
            @update:model-value="(v: string) => (numberValues[f.key] = v)"
            @blur="saveNumberField(f.key, f.min, f.max)"
          >
            <template #extra>
              <span class="settings-page__unit">{{ t(f.unitKey) }}</span>
            </template>
          </van-field>
        </van-cell-group>
        <div class="settings-page__hint">{{ t('settings.timingHint') }}</div>
      </div>

      <div class="settings-page__section">
        <van-button block plain type="danger" :loading="signingOut" data-testid="logout" @click="signOut">
          {{ t('settings.logout') }}
        </van-button>
      </div>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.settings-page {
  padding-bottom: calc(60px + var(--sp-4));

  &__body {
    padding: var(--sp-3) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;

    :deep(.van-cell-group--inset) {
      margin: 0;
    }
  }

  &__section {
    margin-bottom: var(--sp-5);
  }

  &__email {
    display: block;
    font-size: var(--fs-13);
    line-height: 1.5;
    color: var(--ink-2);
    word-break: break-all;
  }

  &__unit {
    font-size: var(--fs-13);
    color: var(--ink-3);
    padding-left: var(--sp-1);
  }

  &__hint {
    padding: var(--sp-2) var(--sp-1) 0;
    font-size: var(--fs-12);
    line-height: 1.6;
    color: var(--ink-3);
  }

  &__actions {
    margin: var(--sp-3) 0 0;
    text-align: right;
  }
}
</style>
