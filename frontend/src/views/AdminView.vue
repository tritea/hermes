<script setup lang="ts">
// 管理员页（api.md 第 11 节，票 14）：用户列表与启停、额度调整、
// 重置邮件、注册开关、审计日志（只有元数据）与汇总统计。非管理员
// 打开时接口会 403——入口按角色渲染，这里仍对失败给出空态。
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { showConfirmDialog, showSuccessToast, showToast } from 'vant'
import { ApiError } from '@/api/client'
import type { AdminUser, AuditItem } from '@/api/schema'
import { useAdminStore } from '@/stores/admin'
import { formatDate } from '@/utils/format'
import AppHeader from '@/components/AppHeader.vue'

const { t } = useI18n({ useScope: 'global' })
const admin = useAdminStore()

const tab = ref<'users' | 'system' | 'audit' | 'stats'>('users')
const search = ref('')
const statusFilter = ref<'all' | 'pending' | 'active' | 'disabled'>('all')
const loadFailed = ref(false)

// quota 弹层的状态：目标用户与两个字段（空串表示“不动”）。
const quotaTarget = ref<AdminUser | null>(null)
const quotaTokens = ref('')
const quotaHolds = ref('')
// 注册开关的确认与审计过滤。
const auditAction = ref('')
const auditPage = ref(1)

const totalPages = computed(() => Math.max(1, Math.ceil(admin.usersTotal / admin.usersQuery.limit)))

onMounted(() => {
  refresh().catch(() => undefined)
})

async function refresh(): Promise<void> {
  loadFailed.value = false
  try {
    await Promise.all([admin.fetchUsers(), admin.fetchSettings()])
  } catch (err) {
    loadFailed.value = true
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

async function searchUsers(): Promise<void> {
  await admin.fetchUsers({ q: search.value, status: statusFilter.value === 'all' ? '' : statusFilter.value, page: 1 })
}

async function switchStatusFilter(value: 'all' | 'pending' | 'active' | 'disabled'): Promise<void> {
  statusFilter.value = value
  await admin.fetchUsers({ status: value === 'all' ? '' : value, page: 1 })
}

async function changePage(page: number): Promise<void> {
  await admin.fetchUsers({ page })
}

// confirmDisable 的确认框列出停用的后果：登录与 Token 立即失效、
// 挂起的调用立即回空回应、请求转 abandoned。
async function toggleStatus(user: AdminUser): Promise<void> {
  const disabling = user.status !== 'disabled'
  if (disabling) {
    try {
      await showConfirmDialog({
        title: t('admin.disableTitle'),
        message: t('admin.disableConsequence', { email: user.email }),
        confirmButtonText: t('admin.disableBtn'),
        cancelButtonText: t('common.cancel'),
      })
    } catch {
      return // 用户取消
    }
  }
  try {
    await admin.setStatus(user.id, disabling ? 'disabled' : 'active')
    showSuccessToast(t('admin.statusChanged'))
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('admin.statusChangeFailed'))
  }
}

async function sendReset(user: AdminUser): Promise<void> {
  try {
    await admin.resetEmail(user.id)
    showSuccessToast(t('admin.resetSent', { email: user.email }))
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('admin.resetFailed'))
  }
}

// closeQuota 点遮罩或关闭键时收起弹层。
function closeQuota(show: boolean): void {
  if (!show) quotaTarget.value = null
}

function openQuota(user: AdminUser): void {
  quotaTarget.value = user
  quotaTokens.value = user.max_tokens === null || user.max_tokens === undefined ? '' : String(user.max_tokens)
  quotaHolds.value = user.max_holds === null || user.max_holds === undefined ? '' : String(user.max_holds)
}

// submitQuota 只提交填了数字的字段；留空 = 不动。
async function submitQuota(): Promise<void> {
  const target = quotaTarget.value
  if (target === null) return
  const patch: { max_tokens?: number | null; max_holds?: number | null } = {}
  if (quotaTokens.value !== '') {
    const n = Number(quotaTokens.value)
    if (!Number.isInteger(n) || n < 0 || n > 20) {
      showToast(t('admin.quotaRangeTokens'))
      return
    }
    patch.max_tokens = n
  }
  if (quotaHolds.value !== '') {
    const n = Number(quotaHolds.value)
    if (!Number.isInteger(n) || n < 0 || n > 30) {
      showToast(t('admin.quotaRangeHolds'))
      return
    }
    patch.max_holds = n
  }
  if (patch.max_tokens === undefined && patch.max_holds === undefined) {
    quotaTarget.value = null
    return // 什么都不改：直接关掉弹层
  }
  try {
    await admin.patchQuota(target.id, patch)
    quotaTarget.value = null
    showSuccessToast(t('admin.quotaChanged'))
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('admin.quotaFailed'))
  }
}

async function switchRegistration(enabled: boolean): Promise<void> {
  const mode = enabled ? 'open' : 'closed'
  try {
    await showConfirmDialog({
      title: t('admin.registrationTitle'),
      message: t(enabled ? 'admin.registrationOpenConfirm' : 'admin.registrationClosedConfirm'),
      confirmButtonText: t('common.confirm'),
      cancelButtonText: t('common.cancel'),
    })
  } catch {
    return // 用户取消：开关回弹由 store 未变更决定（就地重拉）
  }
  try {
    await admin.setRegistrationMode(mode)
    showSuccessToast(t('admin.registrationChanged'))
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
    await admin.fetchSettings()
  }
}

async function loadAudit(): Promise<void> {
  try {
    await admin.fetchAudit(auditPage.value, auditAction.value)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

async function switchTab(name: string | number): Promise<void> {
  if (name === 'audit') await loadAudit()
  if (name === 'stats') {
    try {
      await admin.fetchStats()
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
    }
  }
}

function roleLabel(user: AdminUser): string {
  return user.role === 'admin' ? t('admin.roleAdmin') : t('admin.roleUser')
}

// stateLabel 用户状态的文案：封闭词汇内的走 i18n，词汇外的原样展示。
function stateLabel(user: AdminUser): string {
  const keys: Record<string, string> = {
    active: 'admin.stateActive',
    disabled: 'admin.stateDisabled',
    pending: 'admin.statePending',
  }
  const key = keys[user.status]
  return key === undefined ? user.status : t(key)
}

function quotaLabel(user: AdminUser): string {
  const tokens = user.max_tokens === null || user.max_tokens === undefined ? '—' : String(user.max_tokens)
  const holds = user.max_holds === null || user.max_holds === undefined ? '—' : String(user.max_holds)
  return `${t('admin.maxTokens')} ${tokens} · ${t('admin.maxHolds')} ${holds}`
}

function auditRows(items: AuditItem[]): AuditItem[] {
  return items
}
</script>

<template>
  <div class="admin-page">
    <AppHeader :title="t('admin.title')" />

    <div class="admin-page__content">
      <van-empty v-if="loadFailed" data-testid="admin-load-failed" :description="t('common.loadFailed')">
        <van-button size="small" plain type="primary" @click="refresh">{{ t('common.retry') }}</van-button>
      </van-empty>

      <van-tabs v-else v-model:active="tab" @change="switchTab">
        <!-- 用户 -->
        <van-tab :title="t('admin.usersTab')" name="users">
          <van-search v-model="search" :placeholder="t('admin.searchPlaceholder')" data-testid="admin-search" @search="searchUsers" />
          <van-dropdown-menu>
            <van-dropdown-item ref="statusMenu" :model-value="statusFilter" @change="switchStatusFilter">
              <van-dropdown-item-option value="all">{{ t('admin.statusAll') }}</van-dropdown-item-option>
              <van-dropdown-item-option value="active">{{ t('admin.statusActive') }}</van-dropdown-item-option>
              <van-dropdown-item-option value="disabled">{{ t('admin.statusDisabled') }}</van-dropdown-item-option>
              <van-dropdown-item-option value="pending">{{ t('admin.statusPending') }}</van-dropdown-item-option>
            </van-dropdown-item>
          </van-dropdown-menu>

          <van-loading v-if="admin.loading" class="admin-page__loading" vertical />
          <van-empty v-else-if="admin.users.length === 0" data-testid="admin-users-empty" :description="t('admin.usersEmpty')" />
          <van-cell-group v-else inset data-testid="admin-users-list">
            <van-cell v-for="user in admin.users" :key="user.id" data-testid="admin-user-row">
              <template #title>
                <span class="admin-page__email">{{ user.email }}</span>
                <van-tag :type="user.role === 'admin' ? 'warning' : 'default'" class="admin-page__tag">
                  {{ roleLabel(user) }}
                </van-tag>
                <van-tag :type="user.status === 'active' ? 'success' : user.status === 'disabled' ? 'danger' : 'default'">
                  {{ stateLabel(user) }}
                </van-tag>
              </template>
              <template #label>
                {{ t('admin.lastLogin') }} {{ user.last_login_at === null ? '—' : formatDate(user.last_login_at) }}
                <br />
                {{ quotaLabel(user) }}
              </template>
              <template #value>
                <div class="admin-page__actions">
                  <van-button
                    size="mini"
                    plain
                    round
                    :type="user.status === 'disabled' ? 'success' : 'danger'"
                    data-testid="admin-toggle-status"
                    @click="toggleStatus(user)"
                  >
                    {{ user.status === 'disabled' ? t('admin.enableBtn') : t('admin.disableBtn') }}
                  </van-button>
                  <van-button size="mini" plain round data-testid="admin-reset-email" @click="sendReset(user)">
                    {{ t('admin.resetEmailBtn') }}
                  </van-button>
                  <van-button size="mini" plain round type="primary" data-testid="admin-quota" @click="openQuota(user)">
                    {{ t('admin.quotaBtn') }}
                  </van-button>
                </div>
              </template>
            </van-cell>
          </van-cell-group>
          <van-pagination
            v-if="totalPages > 1"
            v-model:current-page="admin.usersQuery.page"
            :total-items="admin.usersTotal"
            :items-per-page="admin.usersQuery.limit"
            @change="changePage"
          />
        </van-tab>

        <!-- 系统 -->
        <van-tab :title="t('admin.systemTab')" name="system">
          <van-cell-group inset class="admin-page__section">
            <van-cell :title="t('admin.registrationMode')" :label="t('admin.registrationHint')">
              <template #right-icon>
                <van-switch
                  :model-value="admin.settings?.registration_mode === 'open'"
                  data-testid="admin-registration-switch"
                  @update:model-value="switchRegistration"
                />
              </template>
            </van-cell>
            <van-cell :title="t('admin.registrationValue')" :value="admin.settings?.registration_mode ?? '—'" />
          </van-cell-group>
        </van-tab>

        <!-- 审计 -->
        <van-tab :title="t('admin.auditTab')" name="audit">
          <van-search v-model="auditAction" :placeholder="t('admin.auditFilterPlaceholder')" data-testid="admin-audit-filter" @search="loadAudit" />
          <van-empty v-if="admin.audit.length === 0" data-testid="admin-audit-empty" :description="t('admin.auditEmpty')" />
          <van-cell-group v-else inset data-testid="admin-audit-list">
            <van-cell v-for="(item, idx) in auditRows(admin.audit)" :key="idx">
              <template #title>
                <span class="admin-page__action">{{ item.action }}</span>
              </template>
              <template #label>
                {{ item.target_type }} {{ item.target_id }} · IP {{ item.ip === '' ? '—' : item.ip }}
              </template>
              <template #value>
                <span class="admin-page__time tabular">{{ formatDate(item.created_at) }}</span>
              </template>
            </van-cell>
          </van-cell-group>
        </van-tab>

        <!-- 统计 -->
        <van-tab :title="t('admin.statsTab')" name="stats">
          <van-cell-group v-if="admin.stats !== null" inset class="admin-page__section" data-testid="admin-stats">
            <van-cell class="admin-page__stat" :title="t('admin.statUsers')" :value="String(admin.stats.users)" />
            <van-cell class="admin-page__stat" :title="t('admin.statRequests')" :value="String(admin.stats.requests)" />
            <van-cell class="admin-page__stat" :title="t('admin.statHolds')" :value="String(admin.stats.pending_holds)" />
          </van-cell-group>
          <van-loading v-else class="admin-page__loading" vertical />
        </van-tab>
      </van-tabs>
    </div>

    <!-- 额度弹层 -->
    <van-popup :show="quotaTarget !== null" round position="bottom" :style="{ minHeight: '30%' }" @update:show="closeQuota">
      <div class="admin-page__quota">
        <h3>{{ t('admin.quotaTitle') }}</h3>
        <p class="admin-page__quota-hint">{{ t('admin.quotaHint') }}</p>
        <van-form @submit="submitQuota">
          <van-cell-group inset>
            <van-field
              v-model="quotaTokens"
              type="number"
              :label="t('admin.maxTokens')"
              :placeholder="t('admin.quotaPlaceholder')"
              data-testid="admin-quota-tokens"
            />
            <van-field
              v-model="quotaHolds"
              type="number"
              :label="t('admin.maxHolds')"
              :placeholder="t('admin.quotaPlaceholder')"
              data-testid="admin-quota-holds"
            />
          </van-cell-group>
          <div class="admin-page__quota-actions">
            <van-button round type="primary" size="small" native-type="submit" data-testid="admin-quota-save">
              {{ t('common.confirm') }}
            </van-button>
          </div>
        </van-form>
      </div>
    </van-popup>
  </div>
</template>

<style lang="scss" scoped>
.admin-page {
  padding-bottom: calc(60px + var(--sp-4));

  // 桌面端与其余页面一致：内容收进 640px 列居中。
  &__content {
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
  }

  // 标签页与面板内容（搜索框、列表）之间留呼吸空隙：
  // Vant 的 tabs 贴边内容默认 0 间距，视觉上挤成一团。
  :deep(.van-tabs__content) {
    padding-top: var(--sp-3);
  }

  :deep(.van-tabs--card .van-tabs__wrap),
  :deep(.van-tabs__wrap) {
    // 标签条自身与页头分隔，同时给面板的留白配一个顶部呼吸位。
    margin-top: var(--sp-2);
  }

  &__loading {
    padding: var(--sp-6);
    text-align: center;
  }

  &__section {
    margin-top: var(--sp-3);
  }

  &__email {
    margin-right: 6px;
    font-weight: 600;
  }

  &__tag {
    margin-right: 4px;
  }

  &__actions {
    display: flex;
    gap: 6px;
    justify-content: flex-end;
  }

  &__action {
    font-family: var(--font-mono);
    font-size: var(--fs-12);
  }

  &__time {
    font-size: var(--fs-12);
    color: var(--ink-4);
    font-variant-numeric: tabular-nums;
  }

  // 统计行的数字放大加重（等宽数字），其余单元格不动。
  &__stat:deep(.van-cell__value) {
    font-size: var(--fs-20);
    font-weight: 700;
    color: var(--ink-1);
    font-variant-numeric: tabular-nums;
    align-self: center;
  }

  &__quota {
    padding: var(--sp-4);

    h3 {
      margin: 4px 0;
      font-size: var(--fs-17);
      font-weight: 600;
    }
  }

  &__quota-hint {
    font-size: var(--fs-12);
    color: var(--ink-3);
    margin: 4px 0 10px;
    line-height: 1.5;
  }

  &__quota-actions {
    margin: var(--sp-3) var(--sp-4);
    text-align: right;
  }
}
</style>
