<script setup lang="ts">
// 设置页（system-design 第 7 节 /settings）：通知渠道开关（api.md 第 10
// 节 PATCH /settings）、浏览器推送登记（Service Worker 订阅）、修改口令、
// 语言切换、退出登录。推送未配置（服务端 404）或浏览器不支持时优雅降级：
// 提示一句，不报错。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast, showConfirmDialog, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { getSettings, listAgentProxies, listAgentProxyDevices, pairAgentProxy, patchSettings } from '@/api/endpoints'
import type { AgentProxy, PairedDevice } from '@/api/schema'
import { clearLocalPairing, isSecureCryptoAvailable, listLocalPairings, pairWithProxy } from '@/security/pairing'
import type { PairingRecord } from '@/security/pairing'
import type { UserSettings } from '@/api/schema'
import { devicePushRegistered, disablePush, enablePush, pushErrorHint } from '@/push/enroll'
import type { PushEnrollState } from '@/push/enroll'
import { locales, persistLocale } from '@/i18n'
import type { Locale } from '@/i18n'
import AppHeader from '@/components/AppHeader.vue'
import TemplateListEditor from '@/components/TemplateListEditor.vue'
import { useAuthStore } from '@/stores/auth'
import { useTokensStore } from '@/stores/tokens'
import { useRequestsStore } from '@/stores/requests'
import { useNoticesStore } from '@/stores/notices'
import { useRealtimeStore } from '@/stores/realtime'
import { useStepUpStore } from '@/stores/stepUp'
import { stopRealtime } from '@/realtime/wiring'

const { t, locale } = useI18n({ useScope: 'global' })
const router = useRouter()
const auth = useAuthStore()
const tokens = useTokensStore()
const stepUp = useStepUpStore()

// —— 邮箱安全验证（票 26）：解锁状态与“立即锁定” ——
// 剩余分钟数按全页共享的 now 计算，每 30 秒刷新一次；弹窗自己也有倒计时。
const nowMs = ref(Date.now())
let stepUpTicker: number | undefined

onMounted(() => {
  stepUp.loadStatus().catch(() => undefined)
  stepUpTicker = window.setInterval(() => {
    nowMs.value = Date.now()
  }, 30_000)
})

onBeforeUnmount(() => {
  if (stepUpTicker !== undefined) window.clearInterval(stepUpTicker)
})

function remainingMinutes(iso: string | null): number {
  if (iso === null) return 0
  const ms = Date.parse(iso) - nowMs.value
  return Math.max(0, Math.ceil(ms / 60_000))
}

const stepUpUnlockedMinutes = computed(() => remainingMinutes(stepUp.expiresAt))
const stepUpLockedMinutes = computed(() =>
  stepUp.lockUntil > 0
    ? Math.max(0, Math.ceil((stepUp.lockUntil - nowMs.value) / 60_000))
    : remainingMinutes(stepUp.lockedUntil),
)

async function relockNow(): Promise<void> {
  try {
    await stepUp.relock()
    showSuccessToast(t('stepUp.relocked'))
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('settings.changeFailed'))
  }
}

// —— 通知渠道（api.md 第 10 节）：开关即部分更新，失败回滚 ——
const settings = ref<UserSettings | null>(null)
const channelBusy = ref(false)

onMounted(() => {
  getSettings()
    .then((row) => {
      settings.value = row
    })
    .catch(() => undefined) // 读取失败保留 null：开关渲染为关闭
  // 静音来源要列出属主的接入：失败不影响其它设置。
  tokens.load(true).catch(() => undefined)
  refreshDeviceRegistration()
  void loadPairing()
})

// toggleChannel 只管邮件：notify_push 是账号级遗留字段，推送开关已改为
// 按设备（ADR-0012），走 changePush。
async function toggleChannel(on: boolean): Promise<void> {
  if (channelBusy.value) return
  const previous = settings.value
  settings.value = previous ? { ...previous, notify_email: on } : previous
  channelBusy.value = true
  try {
    settings.value = await patchSettings({ notify_email: on })
  } catch (err) {
    settings.value = previous
    if (err instanceof ApiError) {
      showToast(err.message)
    } else {
      showToast(t(pushErrorHint(err) ?? 'settings.channelFailed'))
    }
  } finally {
    channelBusy.value = false
  }
}

// deviceRegistered 是本设备的推送开关状态：来自本浏览器的订阅，而不是
// 账号级设置——电脑/手机各自开关，互不影响（ADR-0012）。
const deviceRegistered = ref(false)

async function refreshDeviceRegistration(): Promise<void> {
  try {
    deviceRegistered.value = await devicePushRegistered()
  } catch {
    // 查询失败按未登记处理：开关再开一次就会重新登记。
  }
}

// changePush 开/关本设备的推送：开走登记链（服务端未配置、浏览器不支持
// 或权限失败都回滚并提示），关走撤销。全程不碰账号级 notify_push。
async function changePush(on: boolean): Promise<void> {
  if (channelBusy.value) return
  const previous = deviceRegistered.value
  deviceRegistered.value = on
  channelBusy.value = true
  try {
    if (on) {
      const state = await enablePush()
      if (state !== 'enabled') {
        deviceRegistered.value = previous
        showToast(t(state === 'unavailable' ? 'settings.pushUnavailable' : 'settings.pushUnsupported'))
        return
      }
    } else {
      await disablePush()
    }
  } catch (err) {
    deviceRegistered.value = previous
    if (err instanceof ApiError) {
      showToast(err.message)
    } else {
      showToast(t(pushErrorHint(err) ?? 'settings.channelFailed'))
    }
  } finally {
    channelBusy.value = false
  }
}

function onEmailChange(value: boolean | number | string): void {
  toggleChannel(value === true).catch(() => undefined)
}

function onPushChange(value: boolean | number | string): void {
  changePush(value === true).catch(() => undefined)
}

const emailOn = computed(() => settings.value?.notify_email ?? false)
const pushOn = computed(() => deviceRegistered.value)

// —— 等待参数（api.md 第 10 节 PATCH /settings 的数值字段）：输入即存，
// 空值跳过（null 表示“未改动”，不是“清零”）。票 18（spec 决策 29）起每
// 个数字字段带一句后果说明（hintKey），贴在各自输入框下方。 ——
const numberFields = [
  { key: 'grace_seconds', min: 0, max: 120, labelKey: 'settings.graceSeconds', unitKey: 'settings.unitSeconds', hintKey: 'settings.hintGrace' },
  { key: 'wait_seconds', min: 10, max: 540, labelKey: 'settings.waitSeconds', unitKey: 'settings.unitSeconds', hintKey: 'settings.hintWait' },
  { key: 'followup_seconds', min: 0, max: 300, labelKey: 'settings.followupSeconds', unitKey: 'settings.unitSeconds', hintKey: 'settings.hintFollowup' },
  { key: 'notify_hourly_cap', min: 10, max: 200, labelKey: 'settings.notifyHourlyCap', unitKey: 'settings.unitPerHour', hintKey: 'settings.hintCap' },
  { key: 'instruction_ttl_hours', min: 1, max: 720, labelKey: 'settings.instructionTtl', unitKey: 'settings.unitHours', hintKey: 'settings.hintTtl' },
  // 一轮结束提醒的在场阈值（票 14）：0 = 每轮都提醒。
  { key: 'turn_notice_idle_minutes', min: 0, max: 1440, labelKey: 'settings.turnNoticeIdle', unitKey: 'settings.unitMinutes', hintKey: 'settings.hintTurnIdle' },
] as const

const numberValues = ref<Record<string, string>>({})

// —— 快捷文案模板（票 P2-04）：两组列表整组保存 ——
const rejectTemplates = ref<string[]>([])
const instructionTemplates = ref<string[]>([])
const templateBusy = ref(false)
const templateMaxEntries = 10
const templateMaxChars = 200

watch(
  settings,
  (row) => {
    if (!row) return
    for (const f of numberFields) {
      const v = (row as unknown as Record<string, number | null>)[f.key]
      numberValues.value[f.key] = v === null || v === undefined ? '' : String(v)
    }
    rejectTemplates.value = [...row.reject_templates]
    instructionTemplates.value = [...row.instruction_templates]
  },
  { immediate: true },
)

async function saveTemplates(key: 'reject_templates' | 'instruction_templates'): Promise<void> {
  if (templateBusy.value) return
  const list = key === 'reject_templates' ? rejectTemplates.value : instructionTemplates.value
  if (list.length > templateMaxEntries) {
    showToast(t('settings.templateLimit', { max: templateMaxEntries }))
    return
  }
  // 刚添加的空行还不算有效模板：等用户输入后再保存。
  if (list.some((item) => item.trim() === '')) return
  if (list.some((item) => [...item].length > templateMaxChars)) {
    showToast(t('settings.templateTooLong', { max: templateMaxChars }))
    return
  }
  const previous = settings.value
  templateBusy.value = true
  try {
    settings.value = await patchSettings({ [key]: list })
    showSuccessToast(t('settings.saved'))
  } catch (err) {
    settings.value = previous
    showToast(err instanceof ApiError ? err.message : t('settings.changeFailed'))
  } finally {
    templateBusy.value = false
  }
}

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

// —— 通知策略（票 P2-03）：静默时段、静音来源、临近超时提醒、超时拒绝 ——
const timezones = ['Asia/Shanghai', 'UTC', 'Asia/Tokyo', 'Asia/Singapore', 'Europe/London', 'America/New_York']
const quietEnabled = ref(false)
const quietStart = ref('23:00')
const quietEnd = ref('08:00')
const quietTZ = ref('Asia/Shanghai')
const mutedIDs = ref<string[]>([])
const policyBusy = ref(false)
const denyMessage = ref('')

watch(
  settings,
  (row) => {
    if (!row) return
    quietEnabled.value = row.quiet_start !== '' && row.quiet_end !== ''
    quietStart.value = row.quiet_start || '23:00'
    quietEnd.value = row.quiet_end || '08:00'
    quietTZ.value = row.quiet_tz || 'Asia/Shanghai'
    mutedIDs.value = [...row.muted_token_ids]
    denyMessage.value = row.deny_message
  },
  { immediate: true },
)

// patchPolicy 是策略类设置的统一保存：先在本地生效，失败回滚并提示。
async function patchPolicy(body: Record<string, unknown>): Promise<void> {
  if (policyBusy.value) return
  const previous = settings.value
  policyBusy.value = true
  try {
    settings.value = await patchSettings(body)
    showSuccessToast(t('settings.saved'))
  } catch (err) {
    settings.value = previous
    showToast(err instanceof ApiError ? err.message : t('settings.changeFailed'))
  } finally {
    policyBusy.value = false
  }
}

async function onQuietToggle(value: boolean | number | string): Promise<void> {
  quietEnabled.value = value === true
  await patchPolicy(
    quietEnabled.value
      ? { quiet_start: quietStart.value, quiet_end: quietEnd.value, quiet_tz: quietTZ.value }
      : { quiet_start: '', quiet_end: '' },
  )
}

async function saveQuietWindow(): Promise<void> {
  if (quietStart.value === quietEnd.value) {
    showToast(t('settings.quietSame'))
    return
  }
  await patchPolicy({ quiet_start: quietStart.value, quiet_end: quietEnd.value, quiet_tz: quietTZ.value })
}

async function saveMuted(): Promise<void> {
  // 渲染时 checkbox-group 会按程序化赋值发一次 change：与已存值相同就
  // 不发请求（否则挂载瞬间就保存一次、还弹已保存提示）。
  const current = settings.value?.muted_token_ids ?? []
  const same = mutedIDs.value.length === current.length && mutedIDs.value.every((id) => current.includes(id))
  if (same) return
  await patchPolicy({ muted_token_ids: mutedIDs.value })
}

const nearTimeoutOn = computed(() => settings.value?.near_timeout_reminder ?? true)
const denyOnTimeoutOn = computed(() => settings.value?.deny_on_timeout ?? false)

function onNearTimeoutChange(value: boolean | number | string): void {
  patchPolicy({ near_timeout_reminder: value === true }).catch(() => undefined)
}

function onDenyOnTimeoutChange(value: boolean | number | string): void {
  patchPolicy({ deny_on_timeout: value === true }).catch(() => undefined)
}

function saveDenyMessage(): void {
  if (denyMessage.value === (settings.value?.deny_message ?? '')) return
  patchPolicy({ deny_message: denyMessage.value }).catch(() => undefined)
}

// —— 设备配对与安全（remote-agent 票 24） ——
// 浏览器本地生成不可导出密钥对并用配对串里的配对码算证明；服务器只转发。
const pairingProxies = ref<AgentProxy[]>([])
const pairAgentID = ref('')
const pairDeviceName = ref('')
const pairString = ref('')
const pairingBusy = ref(false)
const pairedDevices = ref<PairedDevice[]>([])
const localPairings = ref<PairingRecord[]>([])

// onlinePairAgents 可选助手（只列在线——配对请求要送达本机）。
const onlinePairAgents = computed(() => pairingProxies.value.filter((proxy) => proxy.online === true))
const secureCrypto = computed(() => isSecureCryptoAvailable())

async function loadPairing(): Promise<void> {
  try {
    pairingProxies.value = (await listAgentProxies()) ?? []
  } catch {
    pairingProxies.value = []
  }
  try {
    localPairings.value = await listLocalPairings()
  } catch {
    localPairings.value = []
  }
  await loadPairedDevices()
}

async function loadPairedDevices(): Promise<void> {
  if (pairAgentID.value === '') {
    pairedDevices.value = []
    return
  }
  try {
    pairedDevices.value = await listAgentProxyDevices(pairAgentID.value)
  } catch {
    pairedDevices.value = []
  }
}

async function doPair(): Promise<void> {
  if (pairingBusy.value) return
  if (pairAgentID.value === '') {
    showToast(t('settings.pairingNeedAgent'))
    return
  }
  if (!secureCrypto.value) {
    showToast(t('settings.pairingNoCrypto'))
    return
  }
  if (pairDeviceName.value.trim() === '' || pairString.value.trim() === '') {
    showToast(t('settings.pairingNeedAgent'))
    return
  }
  pairingBusy.value = true
  try {
    await pairWithProxy({
      agentID: pairAgentID.value,
      pairingString: pairString.value,
      deviceName: pairDeviceName.value.trim(),
      pairVia: pairAgentProxy,
    })
    showSuccessToast(t('settings.pairingDone'))
    pairString.value = ''
    await loadPairing()
  } catch (err) {
    if (err instanceof ApiError) {
      showToast(err.message)
    } else if (err instanceof Error && err.message === 'invalid pairing string') {
      showToast(t('settings.pairingInvalidCode'))
    } else {
      showToast(t('settings.pairingFailed'))
    }
  } finally {
    pairingBusy.value = false
  }
}

// forgetLocalPairing 只清本机记录（电脑上的撤销需在电脑上执行）。
async function forgetLocalPairing(record: PairingRecord): Promise<void> {
  try {
    await showConfirmDialog({
      title: t('settings.pairingForget'),
      message: t('settings.pairingForgetConfirm'),
      confirmButtonText: t('common.confirm'),
      cancelButtonText: t('common.cancel'),
    })
  } catch {
    return
  }
  await clearLocalPairing(record.proxy_fp)
  await loadPairing()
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
          <!-- 邮箱放 value 槽，与标题同一行；窄屏超长时省略号截断而非折行。 -->
          <van-cell
            :title="t('auth.email')"
            :value="auth.user?.email ?? '—'"
            data-testid="settings-email"
            class="settings-page__email-cell"
          />
          <van-cell :title="t('admin.title')" :value="auth.user?.role ?? '—'" :to="auth.user?.role === 'admin' ? '/admin' : undefined" is-link />
        </van-cell-group>
      </div>

      <div v-if="stepUp.required" class="settings-page__section">
        <h2 class="section-title">{{ t('stepUp.statusTitle') }}</h2>
        <van-cell-group inset>
          <van-cell
            :title="t('stepUp.statusTitle')"
            :label="stepUp.unlocked ? t('stepUp.statusUnlockedHint') : t('stepUp.statusRequired')"
            data-testid="step-up-status"
          >
            <template #value>
              <span v-if="stepUp.unlocked" class="settings-page__step-up-value">
                {{ t('stepUp.statusUnlocked', { minutes: stepUpUnlockedMinutes }) }}
              </span>
              <span v-else-if="stepUpLockedMinutes > 0" class="settings-page__step-up-value">
                {{ t('stepUp.statusLocked', { minutes: stepUpLockedMinutes }) }}
              </span>
            </template>
            <template v-if="stepUp.unlocked" #right-icon>
              <van-button size="mini" plain type="primary" data-testid="step-up-relock" @click="relockNow">
                {{ t('stepUp.relock') }}
              </van-button>
            </template>
          </van-cell>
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
          <!-- 每个数字字段下贴一句后果说明（票 18，spec 决策 29）：不用再
               读一大段集中说明，改哪个数就知道改了会发生什么。 -->
          <template v-for="f in numberFields" :key="f.key">
            <van-field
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
            <p class="settings-page__field-hint" data-testid="settings-field-hint">{{ t(f.hintKey) }}</p>
          </template>
        </van-cell-group>
      </div>

      <div class="settings-page__section">
        <h2 class="section-title">{{ t('settings.policy') }}</h2>
        <van-cell-group inset>
          <van-cell :title="t('settings.quietHours')" :label="t('settings.quietHint')">
            <template #right-icon>
              <van-switch
                size="20"
                :model-value="quietEnabled"
                :disabled="policyBusy"
                data-testid="settings-quiet-toggle"
                @update:model-value="onQuietToggle"
              />
            </template>
          </van-cell>
          <template v-if="quietEnabled">
            <van-field
              v-model="quietStart"
              type="time"
              :label="t('settings.quietStart')"
              data-testid="settings-quiet-start"
              @blur="saveQuietWindow"
            />
            <van-field
              v-model="quietEnd"
              type="time"
              :label="t('settings.quietEnd')"
              data-testid="settings-quiet-end"
              @blur="saveQuietWindow"
            />
            <van-field :label="t('settings.timezone')">
              <template #input>
                <select v-model="quietTZ" class="settings-page__select" data-testid="settings-quiet-tz" @change="saveQuietWindow">
                  <option v-for="tz in timezones" :key="tz" :value="tz">{{ tz }}</option>
                </select>
              </template>
            </van-field>
          </template>
          <van-cell :title="t('settings.nearTimeout')" :label="t('settings.nearTimeoutHint')">
            <template #right-icon>
              <van-switch
                size="20"
                :model-value="nearTimeoutOn"
                :disabled="policyBusy"
                data-testid="settings-near-timeout-toggle"
                @update:model-value="onNearTimeoutChange"
              />
            </template>
          </van-cell>
          <van-cell :title="t('settings.mutedSources')" :label="t('settings.mutedHint')">
            <template #label>
              <div class="settings-page__hint settings-page__hint--top">{{ t('settings.mutedHint') }}</div>
              <van-checkbox-group v-model="mutedIDs" data-testid="settings-muted-list" @change="saveMuted">
                <van-checkbox
                  v-for="item in tokens.items.filter((it) => it.revoked_at === null)"
                  :key="item.id"
                  :name="item.id"
                  class="settings-page__muted-item"
                >
                  {{ item.name }}
                </van-checkbox>
              </van-checkbox-group>
              <div v-if="tokens.items.filter((it) => it.revoked_at === null).length === 0" class="settings-page__hint">
                {{ t('settings.noIntegrations') }}
              </div>
            </template>
          </van-cell>
        </van-cell-group>
        <div class="settings-page__hint">{{ t('settings.policyHint') }}</div>
      </div>

      <div class="settings-page__section" data-testid="settings-pairing">
        <h2 class="section-title">{{ t('settings.pairingSection') }}</h2>
        <div class="settings-page__hint settings-page__hint--top">{{ t('settings.pairingIntro') }}</div>
        <van-cell-group inset>
          <van-cell :title="t('settings.pairingAgent')" :label="onlinePairAgents.length === 0 ? t('settings.pairingNoAgents') : ''">
            <template #value>
              <select v-model="pairAgentID" class="settings-page__select" data-testid="pair-agent" @change="loadPairedDevices">
                <option value="">{{ t('settings.pairingAgent') }}</option>
                <option v-for="agent in onlinePairAgents" :key="agent.agent_id" :value="agent.agent_id">
                  {{ agent.name || agent.agent_id }}
                </option>
              </select>
            </template>
          </van-cell>
          <van-field
            v-model="pairDeviceName"
            :label="t('settings.pairingDeviceName')"
            :placeholder="t('settings.pairingDeviceNamePlaceholder')"
            data-testid="pair-device-name"
          />
          <van-field
            v-model="pairString"
            :label="t('settings.pairingCode')"
            :placeholder="t('settings.pairingCodePlaceholder')"
            data-testid="pair-string"
          />
        </van-cell-group>
        <p v-if="!secureCrypto" class="settings-page__field-hint" data-testid="pair-insecure">{{ t('settings.pairingNoCrypto') }}</p>
        <div class="settings-page__actions">
          <van-button
            round
            type="primary"
            size="small"
            :loading="pairingBusy"
            :disabled="pairingBusy || !secureCrypto"
            data-testid="pair-submit"
            @click="doPair"
          >{{ t('settings.pairingBtn') }}</van-button>
        </div>

        <h3 class="settings-page__subtitle">{{ t('settings.pairingDevicesTitle') }}</h3>
        <van-cell-group inset data-testid="pair-device-list">
          <van-cell v-if="pairedDevices.length === 0" :title="t('settings.pairingDevicesEmpty')" />
          <van-cell v-for="dev in pairedDevices" :key="dev.device_id" :title="dev.name" :label="dev.device_id" />
        </van-cell-group>

        <h3 class="settings-page__subtitle">{{ t('settings.pairingLocalTitle') }}</h3>
        <van-cell-group inset data-testid="pair-local-list">
          <van-cell v-if="localPairings.length === 0" :title="t('settings.pairingLocalEmpty')" />
          <van-cell
            v-for="record in localPairings"
            :key="record.proxy_fp"
            :title="record.agent_id"
            :label="record.proxy_fp"
            class="settings-page__pair-cell"
          >
            <template #right-icon>
              <van-button size="mini" plain type="danger" data-testid="pair-forget" @click="forgetLocalPairing(record)">
                {{ t('settings.pairingForget') }}
              </van-button>
            </template>
          </van-cell>
        </van-cell-group>
      </div>

      <div class="settings-page__section">
        <h2 class="section-title">{{ t('settings.denySection') }}</h2>
        <van-cell-group inset>
          <van-cell :title="t('settings.denyOnTimeout')" :label="t('settings.denyOnTimeoutHint')">
            <template #right-icon>
              <van-switch
                size="20"
                :model-value="denyOnTimeoutOn"
                :disabled="policyBusy"
                data-testid="settings-deny-timeout-toggle"
                @update:model-value="onDenyOnTimeoutChange"
              />
            </template>
          </van-cell>
        </van-cell-group>
        <van-field
          v-if="denyOnTimeoutOn"
          v-model="denyMessage"
          rows="2"
          autosize
          type="textarea"
          maxlength="500"
          show-word-limit
          :label="t('settings.denyMessage')"
          :placeholder="t('settings.denyMessagePlaceholder')"
          data-testid="settings-deny-message"
          @blur="saveDenyMessage"
        />
      </div>

      <div class="settings-page__section">
        <h2 class="section-title">{{ t('settings.templates') }}</h2>
        <div class="settings-page__hint settings-page__hint--top">{{ t('settings.templatesHint') }}</div>
        <TemplateListEditor
          id="reject_templates"
          v-model="rejectTemplates"
          :label="t('settings.rejectTemplates')"
          :max="templateMaxEntries"
          :max-length="templateMaxChars"
          @commit="saveTemplates('reject_templates')"
        />
        <TemplateListEditor
          id="instruction_templates"
          v-model="instructionTemplates"
          :label="t('settings.instructionTemplates')"
          :max="templateMaxEntries"
          :max-length="templateMaxChars"
          @commit="saveTemplates('instruction_templates')"
        />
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
@use './settings-cells';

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

  &__unit {
    font-size: var(--fs-13);
    color: var(--ink-3);
    padding-left: var(--sp-1);
  }

  &__step-up-value {
    font-size: var(--fs-13);
    color: var(--ink-2);
  }

  &__select {
    width: 100%;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    padding: 6px 8px;
    background: var(--surface);
    color: var(--ink-1);
    font-size: var(--fs-14);
  }

  &__muted-item {
    margin-bottom: var(--sp-2);
  }

  &__hint {
    padding: var(--sp-2) var(--sp-1) 0;
    font-size: var(--fs-12);
    line-height: 1.6;
    color: var(--ink-3);

    &--top {
      padding: 0 var(--sp-1) var(--sp-2);
    }
  }

  // 数字字段的后果说明行（票 18）：贴在输入框正下方，卡片内弱化小字。
  &__subtitle {
    font-size: var(--fs-13);
    font-weight: 600;
    color: var(--ink-2);
    margin: var(--sp-3) 0 var(--sp-2);
  }

  &__field-hint {
    padding: 0 var(--sp-3) var(--sp-2);
    font-size: var(--fs-12);
    line-height: 1.5;
    color: var(--ink-4);
  }

  &__actions {
    margin: var(--sp-3) 0 0;
    text-align: right;
  }
}
</style>
