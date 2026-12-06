<script setup lang="ts">
// 历史页（P2-01）：筛选表单（状态/类型/工具/接入/时间范围/高风险/决策
// 来源/摘要搜索）+ 分页表格 + CSV 导出 + 统计区（卡片 + 分布小表）。
// 行点击进请求详情；正文超保留期的行如实标注“正文已过期清除”。
// 统计的轮次是 Stop 入口事件数的近似口径，页面照服务端标注呈现。
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { showSuccessToast, showToast } from 'vant'
import { ApiError } from '@/api/client'
import { exportRequestsCSV, getRequestStats, listRequestsHistory } from '@/api/endpoints'
import type { RequestHistoryQuery } from '@/api/endpoints'
import type { RequestStats, RequestSummary } from '@/api/schema'
import { useTokensStore } from '@/stores/tokens'
import { formatDate } from '@/utils/format'
import AppHeader from '@/components/AppHeader.vue'
import EmptyState from '@/components/EmptyState.vue'

const { t } = useI18n({ useScope: 'global' })
const tokens = useTokensStore()

type PageState = 'loading' | 'ready' | 'error'
const state = ref<PageState>('loading')
const items = ref<RequestSummary[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = 20

// filters 是表单的草稿态：raw 存表单控件值，apply 时才编成查询参数
// （不可变：每次查询生成新的 query 对象，不就地改旧值）。
const raw = reactive({
  status: 'done' as 'done' | 'all',
  kind: '',
  tool_name: '',
  token_id: '',
  decision_via: '',
  from: '',
  to: '',
  risk: false,
  q: '',
})

const stats = ref<RequestStats | null>(null)

// queryOf 把表单草稿编成 API 查询：日期控件给本地时区的日界。
function queryOf(currentPage: number): RequestHistoryQuery {
  return {
    status: raw.status,
    kind: raw.kind === '' ? undefined : raw.kind,
    tool_name: raw.tool_name === '' ? undefined : raw.tool_name,
    token_id: raw.token_id === '' ? undefined : raw.token_id,
    decision_via: raw.decision_via === '' ? undefined : raw.decision_via,
    from: raw.from === '' ? undefined : new Date(`${raw.from}T00:00:00`).toISOString(),
    to: raw.to === '' ? undefined : new Date(`${raw.to}T23:59:59.999`).toISOString(),
    risk: raw.risk ? true : undefined,
    q: raw.q === '' ? undefined : raw.q,
    page: currentPage,
    limit: pageSize,
  }
}

async function load(currentPage: number): Promise<void> {
  state.value = 'loading'
  try {
    const res = await listRequestsHistory(queryOf(currentPage))
    items.value = res.items
    total.value = res.total ?? res.items.length
    page.value = currentPage
    state.value = 'ready'
  } catch (err) {
    state.value = 'error'
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

async function loadStats(): Promise<void> {
  try {
    stats.value = await getRequestStats()
  } catch {
    stats.value = null // 统计加载失败不挡历史列表，区块显示为空态
  }
}

function search(): void {
  load(1).catch(() => undefined)
}

function resetFilters(): void {
  raw.status = 'done'
  raw.kind = ''
  raw.tool_name = ''
  raw.token_id = ''
  raw.decision_via = ''
  raw.from = ''
  raw.to = ''
  raw.risk = false
  raw.q = ''
  search()
}

function changePage(next: number): void {
  load(next).catch(() => undefined)
}

const exporting = ref(false)
async function exportCSV(): Promise<void> {
  if (exporting.value) return
  exporting.value = true
  try {
    await exportRequestsCSV(queryOf(1))
    showSuccessToast(t('history.exported'))
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('history.exportFailed'))
  } finally {
    exporting.value = false
  }
}

// statusKey / kindKey / viaKey 把封闭词汇收敛成 i18n 键；未知值原样展示。
const statusKeys: Record<string, string> = {
  pending: 'request.statusPending',
  approved: 'request.statusApproved',
  denied: 'request.statusDenied',
  denied_interrupt: 'request.statusDeniedInterrupt',
  answered: 'request.statusAnswered',
  handed_back: 'request.statusHandedBack',
  expired: 'request.statusExpired',
  denied_timeout: 'request.statusDeniedTimeout',
  client_gone: 'request.statusClientGone',
  abandoned: 'request.statusAbandoned',
}
const kindKeys: Record<string, string> = {
  permission: 'request.kindPermission',
  question: 'request.kindQuestion',
  plan: 'request.kindPlan',
}
const viaKeys: Record<string, string> = {
  web: 'history.viaWeb',
  api: 'history.viaApi',
  system: 'history.viaSystem',
}
function statusLabel(status: string): string {
  const key = statusKeys[status]
  return key === undefined ? status : t(key)
}
function kindLabel(kind: string): string {
  const key = kindKeys[kind]
  return key === undefined ? kind : t(key)
}
function viaLabel(via: string): string {
  const key = viaKeys[via]
  return key === undefined ? via : t(key)
}
function decisionLabel(item: RequestSummary): string {
  if (item.status === 'pending') return '—'
  return statusLabel(item.status)
}

// percentOf 比率转百分数文本：0 显示 0%。
function percentOf(rate: number): string {
  return `${Math.round(rate * 100)}%`
}
// waitText 等待时长：秒取整；无样本显示 —。
function waitText(seconds: number, samples: number): string {
  return samples === 0 ? '—' : `${Math.round(seconds)}s`
}

const totalPages = computed(() => Math.max(1, Math.ceil(total.value / pageSize)))

onMounted(() => {
  load(1).catch(() => undefined)
  loadStats().catch(() => undefined)
  tokens.load(true).catch(() => undefined)
})
</script>

<template>
  <div class="history-page" data-testid="history-page">
    <AppHeader :title="t('history.title')">
      <template #actions>
        <van-button
          size="small"
          plain
          icon="down"
          :loading="exporting"
          data-testid="history-export"
          @click="exportCSV"
        >
          {{ t('history.export') }}
        </van-button>
      </template>
    </AppHeader>

    <!-- 统计区：卡片 + 分布小表 -->
    <section class="history-page__section" data-testid="history-stats">
      <div v-if="stats === null" class="history-page__quiet">{{ t('history.statsEmpty') }}</div>
      <template v-else>
        <div class="history-stats">
          <div class="history-stat card" data-testid="history-stat-total">
            <div class="history-stat__value tabular">{{ stats.total }}</div>
            <div class="history-stat__label">{{ t('history.statTotal') }}</div>
          </div>
          <div class="history-stat card" data-testid="history-stat-decided">
            <div class="history-stat__value tabular">{{ stats.decided }}</div>
            <div class="history-stat__label">{{ t('history.statDecided') }}</div>
          </div>
          <div class="history-stat card" data-testid="history-stat-wait">
            <div class="history-stat__value tabular">{{ waitText(stats.avg_wait_seconds, stats.wait_samples) }}</div>
            <div class="history-stat__label">{{ t('history.statAvgWait') }}</div>
          </div>
          <div class="history-stat card" data-testid="history-stat-timeout">
            <div class="history-stat__value tabular">{{ percentOf(stats.timeout_rate) }}</div>
            <div class="history-stat__label">{{ t('history.statTimeout') }}</div>
          </div>
          <div class="history-stat card" data-testid="history-stat-local">
            <div class="history-stat__value tabular">{{ percentOf(stats.local_handled_rate) }}</div>
            <div class="history-stat__label">{{ t('history.statLocal') }}</div>
          </div>
          <div class="history-stat card" data-testid="history-stat-turn">
            <div class="history-stat__value tabular">{{ stats.turn_count }}</div>
            <div class="history-stat__label">{{ t('history.statTurns') }}</div>
            <div class="history-stat__hint">{{ t('history.turnApprox') }}</div>
          </div>
        </div>
        <div class="history-dist card" data-testid="history-distributions">
          <div class="history-dist__col">
            <div class="history-dist__title">{{ t('history.distByToken') }}</div>
            <div v-if="stats.by_token.length === 0" class="history-dist__empty">—</div>
            <div v-for="bucket in stats.by_token.slice(0, 5)" :key="`t-${bucket.key}`" class="history-dist__row">
              <span class="history-dist__key">{{ bucket.key === '' ? t('history.unknownKey') : bucket.key }}</span>
              <span class="history-dist__count tabular">{{ bucket.count }}</span>
            </div>
          </div>
          <div class="history-dist__col">
            <div class="history-dist__title">{{ t('history.distByProject') }}</div>
            <div v-if="stats.by_project.length === 0" class="history-dist__empty">—</div>
            <div v-for="bucket in stats.by_project.slice(0, 5)" :key="`p-${bucket.key}`" class="history-dist__row">
              <span class="history-dist__key">{{ bucket.key === '' ? t('history.unknownKey') : bucket.key }}</span>
              <span class="history-dist__count tabular">{{ bucket.count }}</span>
            </div>
          </div>
          <div class="history-dist__col">
            <div class="history-dist__title">{{ t('history.distByTool') }}</div>
            <div v-if="stats.by_tool.length === 0" class="history-dist__empty">—</div>
            <div v-for="bucket in stats.by_tool.slice(0, 5)" :key="`o-${bucket.key}`" class="history-dist__row">
              <span class="history-dist__key">{{ bucket.key === '' ? t('history.unknownKey') : bucket.key }}</span>
              <span class="history-dist__count tabular">{{ bucket.count }}</span>
            </div>
          </div>
          <div class="history-dist__col">
            <div class="history-dist__title">{{ t('history.distByStatus') }}</div>
            <div v-for="(count, status) in stats.by_status" :key="status" class="history-dist__row">
              <span class="history-dist__key">{{ statusLabel(String(status)) }}</span>
              <span class="history-dist__count tabular">{{ count }}</span>
            </div>
          </div>
        </div>
      </template>
    </section>

    <!-- 筛选表单 -->
    <section class="history-page__section">
      <div class="history-filters card" data-testid="history-filters">
        <div class="history-filters__grid">
          <label class="history-field">
            <span class="history-field__label">{{ t('history.fieldStatus') }}</span>
            <select v-model="raw.status" class="history-field__input" data-testid="history-filter-status">
              <option value="done">{{ t('history.statusDone') }}</option>
              <option value="all">{{ t('history.statusAll') }}</option>
            </select>
          </label>
          <label class="history-field">
            <span class="history-field__label">{{ t('history.fieldKind') }}</span>
            <select v-model="raw.kind" class="history-field__input" data-testid="history-filter-kind">
              <option value="">{{ t('history.any') }}</option>
              <option value="permission">{{ t('request.kindPermission') }}</option>
              <option value="question">{{ t('request.kindQuestion') }}</option>
              <option value="plan">{{ t('request.kindPlan') }}</option>
            </select>
          </label>
          <label class="history-field">
            <span class="history-field__label">{{ t('history.fieldToken') }}</span>
            <select v-model="raw.token_id" class="history-field__input" data-testid="history-filter-token">
              <option value="">{{ t('history.any') }}</option>
              <option v-for="tok in tokens.items" :key="tok.id" :value="tok.id">{{ tok.name }}</option>
            </select>
          </label>
          <label class="history-field">
            <span class="history-field__label">{{ t('history.fieldVia') }}</span>
            <select v-model="raw.decision_via" class="history-field__input" data-testid="history-filter-via">
              <option value="">{{ t('history.any') }}</option>
              <option value="web">{{ t('history.viaWeb') }}</option>
              <option value="api">{{ t('history.viaApi') }}</option>
              <option value="system">{{ t('history.viaSystem') }}</option>
            </select>
          </label>
          <label class="history-field">
            <span class="history-field__label">{{ t('history.fieldFrom') }}</span>
            <input v-model="raw.from" type="date" class="history-field__input" data-testid="history-filter-from" />
          </label>
          <label class="history-field">
            <span class="history-field__label">{{ t('history.fieldTo') }}</span>
            <input v-model="raw.to" type="date" class="history-field__input" data-testid="history-filter-to" />
          </label>
          <label class="history-field">
            <span class="history-field__label">{{ t('history.fieldTool') }}</span>
            <input v-model="raw.tool_name" type="text" class="history-field__input" :placeholder="t('history.toolPlaceholder')" data-testid="history-filter-tool" />
          </label>
          <label class="history-field">
            <span class="history-field__label">{{ t('history.fieldQ') }}</span>
            <input v-model="raw.q" type="text" class="history-field__input" :placeholder="t('history.qPlaceholder')" data-testid="history-filter-q" />
          </label>
        </div>
        <div class="history-filters__actions">
          <label class="history-risk" data-testid="history-filter-risk-wrap">
            <input v-model="raw.risk" type="checkbox" data-testid="history-filter-risk" />
            <span>{{ t('history.fieldRisk') }}</span>
          </label>
          <van-button size="small" plain data-testid="history-filter-reset" @click="resetFilters">
            {{ t('history.reset') }}
          </van-button>
          <van-button size="small" type="primary" data-testid="history-filter-submit" @click="search">
            {{ t('history.search') }}
          </van-button>
        </div>
      </div>
    </section>

    <!-- 结果表 -->
    <section class="history-page__section">
      <van-empty v-if="state === 'error'" image="error" :description="t('common.loadFailed')">
        <van-button size="small" plain type="primary" @click="search">{{ t('common.retry') }}</van-button>
      </van-empty>
      <div v-else-if="state === 'loading'" class="history-page__skeleton">
        <van-skeleton title :row="1" :loading="true" />
      </div>
      <div v-else-if="items.length === 0" data-testid="history-empty">
        <EmptyState :text="t('history.empty')" />
      </div>
      <div v-else class="history-list card" data-testid="history-list">
        <router-link
          v-for="item in items"
          :key="item.id"
          :to="`/requests/${item.id}`"
          class="history-row"
          data-testid="history-row"
        >
          <span class="history-row__kind">{{ kindLabel(item.kind) }}</span>
          <span class="history-row__main">
            <span class="history-row__summary">{{ item.summary === '' ? item.tool_name : item.summary }}</span>
            <span class="history-row__meta">
              {{ item.token.name }}<template v-if="item.session.project_name !== ''"> · {{ item.session.project_name }}</template>
            </span>
          </span>
          <span class="history-row__side">
            <span class="history-row__status" :class="{ 'history-row__status--pending': item.status === 'pending' }" data-testid="history-row-status">
              {{ decisionLabel(item) }}
            </span>
            <span class="history-row__time tabular">{{ formatDate(item.created_at) }}</span>
            <span v-if="item.content_available === false" class="history-row__expired" data-testid="history-row-expired">
              {{ t('history.contentExpired') }}
            </span>
          </span>
        </router-link>
      </div>
      <div v-if="totalPages > 1" class="history-page__pagination">
        <van-pagination
          v-model="page"
          :total-items="total"
          :items-per-page="pageSize"
          :show-page-size="3"
          force-ellipses
          data-testid="history-pagination"
          @change="changePage"
        />
      </div>
    </section>
  </div>
</template>

<style lang="scss" scoped>
.history-page {
  padding-bottom: calc(60px + var(--sp-4));

  &__section {
    padding: var(--sp-2) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
  }

  &__quiet {
    padding: var(--sp-4);
    font-size: var(--fs-13);
    color: var(--ink-4);
    border: 1px dashed var(--border);
    border-radius: var(--radius-md);
    text-align: center;
  }

  &__skeleton {
    padding: var(--sp-3);
  }

  &__pagination {
    display: flex;
    justify-content: center;
    padding: var(--sp-3) 0 0;
  }
}

.history-stats {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: var(--sp-2);

  @media (min-width: 720px) {
    grid-template-columns: repeat(6, 1fr);
  }
}

.history-stat {
  padding: var(--sp-2) var(--sp-3);

  &__value {
    font-size: var(--fs-17);
    font-weight: 700;
    color: var(--ink-1);
  }

  &__label {
    margin-top: 2px;
    font-size: var(--fs-11);
    color: var(--ink-3);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  &__hint {
    margin-top: 1px;
    font-size: var(--fs-11);
    color: var(--ink-4);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
}

.history-dist {
  margin-top: var(--sp-2);
  padding: var(--sp-2) var(--sp-3);
  display: grid;
  grid-template-columns: 1fr;
  gap: var(--sp-2);

  @media (min-width: 720px) {
    grid-template-columns: repeat(4, 1fr);
  }

  &__title {
    font-size: var(--fs-12);
    font-weight: 600;
    color: var(--ink-2);
    margin-bottom: 4px;
  }

  &__row {
    display: flex;
    justify-content: space-between;
    gap: var(--sp-2);
    font-size: var(--fs-12);
    line-height: 1.7;
  }

  &__key {
    color: var(--ink-3);
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__count {
    color: var(--ink-2);
    flex-shrink: 0;
  }

  &__empty {
    color: var(--ink-4);
    font-size: var(--fs-12);
  }
}

.history-filters {
  padding: var(--sp-3);

  &__grid {
    display: grid;
    grid-template-columns: 1fr;
    gap: var(--sp-2);

    @media (min-width: 720px) {
      grid-template-columns: repeat(4, 1fr);
    }
  }

  &__actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: var(--sp-3);
  }
}

.history-field {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;

  &__label {
    font-size: var(--fs-11);
    color: var(--ink-3);
  }

  &__input {
    height: 30px;
    padding: 0 8px;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--surface);
    color: var(--ink-1);
    font-size: var(--fs-13);
    min-width: 0;

    &:focus {
      outline: none;
      border-color: var(--accent);
    }
  }
}

.history-risk {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-right: auto;
  font-size: var(--fs-13);
  color: var(--ink-2);
  cursor: pointer;
}

.history-list {
  overflow: hidden;
}

.history-row {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 10px var(--sp-3);
  border-bottom: 1px solid var(--border);
  text-decoration: none;
  transition: background var(--dur) var(--ease);

  &:last-child {
    border-bottom: none;
  }

  &:hover {
    background: var(--surface-2);
  }

  &__kind {
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 600;
    color: var(--accent-strong);
    background: var(--accent-tint);
    border-radius: 6px;
    padding: 2px 7px;
  }

  &__main {
    flex: 1;
    min-width: 0;
  }

  &__summary {
    display: block;
    font-size: var(--fs-13);
    font-weight: 500;
    color: var(--ink-1);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  &__meta {
    display: block;
    font-size: var(--fs-11);
    color: var(--ink-4);
    margin-top: 1px;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  &__side {
    flex-shrink: 0;
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 2px;
  }

  &__status {
    font-size: var(--fs-12);
    color: var(--ink-2);

    &--pending {
      color: var(--warning);
    }
  }

  &__time {
    font-size: var(--fs-11);
    color: var(--ink-4);
  }

  &__expired {
    font-size: var(--fs-11);
    color: var(--ink-4);
    background: var(--surface-2);
    border-radius: 4px;
    padding: 0 5px;
  }
}
</style>
