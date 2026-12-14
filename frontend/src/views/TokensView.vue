<script setup lang="ts">
// Token 列表（api.md 第 6 节 GET /tokens）：没有明文，只有名称、标识、
// 时间与吊销状态；吊销带确认。行首是名称首字的圆角方块头像。远程助手
// 行（purpose=agent，票 31）没有值守/策略概念，只保留吊销。
import { onMounted, ref } from 'vue'
import { storeToRefs } from 'pinia'
import { useI18n } from 'vue-i18n'
import { showToast, showConfirmDialog, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { revokeToken } from '@/api/endpoints'
import { defaultTokenPolicy, tokenPolicyOf } from '@/api/schema'
import type { TokenItem, TokenPolicy } from '@/api/schema'
import { useTokensStore } from '@/stores/tokens'
import { formatDate } from '@/utils/format'
import AppHeader from '@/components/AppHeader.vue'
import TokenPolicyForm from '@/components/TokenPolicyForm.vue'

const { t } = useI18n({ useScope: 'global' })
const tokens = useTokensStore()
const { items, loading, loaded } = storeToRefs(tokens)

onMounted(() => {
  refresh().catch(() => undefined)
})

async function refresh(force = true): Promise<void> {
  try {
    await tokens.load(force)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// —— 列表内值守开关：本地先行，失败回滚（store 负责）并由这里提示 ——
async function toggleWatch(item: TokenItem, value: boolean | number | string): Promise<void> {
  try {
    await tokens.setWatchMode(item.id, value === true)
    // 面板开着时同步副本，避免随后保存把开关改回旧值。
    if (expandedId.value === item.id) draft.value = { ...draft.value, watch_mode: value === true }
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('tokens.watchFailed'))
  }
}

// —— 内联策略编辑面板：每次打开都取当前行的副本，取消不写回 ——
const expandedId = ref<string | null>(null)
const draft = ref<TokenPolicy>(defaultTokenPolicy())
const saving = ref(false)

function togglePolicy(item: TokenItem): void {
  if (expandedId.value === item.id) {
    closePolicy()
    return
  }
  expandedId.value = item.id
  draft.value = tokenPolicyOf(item)
}

function closePolicy(): void {
  expandedId.value = null
}

async function savePolicy(item: TokenItem): Promise<void> {
  if (saving.value) return
  saving.value = true
  try {
    await tokens.patchPolicy(item.id, draft.value)
    showSuccessToast(t('tokens.policySaved'))
    closePolicy()
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('tokens.policySaveFailed'))
  } finally {
    saving.value = false
  }
}

// initialOf 取名称首字符做头像；空名兜底用问号。
function initialOf(name: string): string {
  return name.trim().charAt(0).toUpperCase() || '?'
}

async function revoke(item: TokenItem): Promise<void> {
  try {
    await showConfirmDialog({
      title: t('tokens.revoke'),
      message: t('tokens.revokeConfirm'),
      confirmButtonText: t('common.confirm'),
      cancelButtonText: t('common.cancel'),
    })
  } catch {
    return // 用户取消
  }
  try {
    await revokeToken(item.id)
    showSuccessToast(t('tokens.revoke'))
    if (expandedId.value === item.id) closePolicy()
    await refresh()
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('tokens.revokeFailed'))
  }
}
</script>

<template>
  <div class="tokens-page">
    <AppHeader :title="t('tokens.title')">
      <template #actions>
        <router-link to="/tokens/new" class="tokens-page__new-link">
          <van-button size="small" round type="primary" data-testid="token-new-link">
            <van-icon name="plus" />
            {{ t('tokens.create') }}
          </van-button>
        </router-link>
      </template>
    </AppHeader>

    <div v-if="loading && !loaded" class="tokens-page__skeleton">
      <div v-for="i in 3" :key="i" class="tokens-page__sk card">
        <van-skeleton avatar title :row="1" :loading="true" />
      </div>
    </div>
    <van-empty v-else-if="loaded && items.length === 0" data-testid="tokens-empty" :description="t('tokens.listEmpty')" />
    <div v-else class="tokens-page__list" data-testid="tokens-list">
      <div v-for="item in items" :key="item.id" class="token-row card" :class="{ 'token-row--revoked': item.revoked_at !== null }">
        <div class="token-row__head">
          <span class="token-row__avatar" aria-hidden="true">{{ initialOf(item.name) }}</span>
          <div class="token-row__main">
            <div class="token-row__name-row">
              <span class="token-row__name">{{ item.name }}</span>
              <span v-if="item.purpose === 'agent'" class="token-row__tag" data-testid="token-agent-chip">{{ t('tokens.agentPurpose') }}</span>
              <span v-if="item.revoked_at !== null" class="token-row__tag">{{ t('tokens.revoked') }}</span>
              <span v-else-if="item.watch_mode" class="token-row__chip" data-testid="token-watch-chip">{{ t('tokens.watchOn') }}</span>
            </div>
            <span class="token-row__meta tabular">
              {{ t('tokens.createdAt') }} {{ formatDate(item.created_at) }} ·
              {{ item.last_used_at === null ? t('tokens.neverUsed') : `${t('tokens.lastUsedAt')} ${formatDate(item.last_used_at)}` }}
            </span>
            <span class="token-row__meta token-row__meta--mono">{{ item.public_id }}</span>
          </div>
          <div v-if="item.revoked_at === null" class="token-row__side">
            <!-- 值守/事件策略是 hook 专属概念（票 31）：远程助手行不出现
                 这两个入口（接口对 agent 码也无意义），只保留吊销。 -->
            <van-switch
              v-if="item.purpose !== 'agent'"
              size="20"
              :model-value="item.watch_mode"
              :aria-label="t('tokens.watchMode')"
              :data-testid="`watch-${item.public_id}`"
              @update:model-value="(value: boolean | number | string) => toggleWatch(item, value)"
            />
            <div class="token-row__buttons">
              <van-button
                v-if="item.purpose !== 'agent'"
                size="small"
                plain
                round
                :data-testid="`policy-${item.public_id}`"
                @click="togglePolicy(item)"
              >
                {{ t('tokens.policy') }}
              </van-button>
              <van-button
                size="small"
                plain
                round
                type="danger"
                :data-testid="`revoke-${item.public_id}`"
                @click="revoke(item)"
              >
                {{ t('tokens.revoke') }}
              </van-button>
            </div>
          </div>
        </div>

        <div v-if="expandedId === item.id" class="token-row__panel">
          <TokenPolicyForm v-model="draft" :busy="saving" />
          <div class="token-row__panel-actions">
            <van-button size="small" plain round @click="closePolicy">{{ t('tokens.policyCancel') }}</van-button>
            <van-button size="small" type="primary" round :loading="saving" data-testid="policy-save" @click="savePolicy(item)">
              {{ t('tokens.policySave') }}
            </van-button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.tokens-page {
  padding-bottom: calc(60px + var(--sp-4));

  &__new-link {
    text-decoration: none;
  }

  &__skeleton {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-3) var(--sp-4) 0;
  }

  &__sk {
    padding: var(--sp-3) var(--sp-4);
  }

  &__list {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-3) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
  }
}

.token-row {
  padding: var(--sp-3) var(--sp-4);

  &--revoked {
    opacity: 0.62;
  }

  &__head {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }

  &__avatar {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 38px;
    height: 38px;
    border-radius: var(--radius-sm);
    background: var(--accent-tint);
    color: var(--accent-strong);
    font-size: var(--fs-15);
    font-weight: 600;
  }

  &__main {
    flex: 1;
    min-width: 0;
  }

  &__name-row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-width: 0;
  }

  &__name {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  &__tag {
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 600;
    color: var(--danger);
    background: var(--danger-tint);
    border-radius: 6px;
    padding: 1px 7px;
  }

  &__chip {
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 600;
    color: var(--accent-strong);
    background: var(--accent-tint);
    border-radius: 6px;
    padding: 1px 7px;
  }

  &__meta {
    display: block;
    font-size: var(--fs-12);
    color: var(--ink-3);
    margin-top: 2px;

    &--mono {
      font-family: var(--font-mono);
      color: var(--ink-4);
      word-break: break-all;
    }
  }

  &__side {
    flex-shrink: 0;
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: var(--sp-2);
  }

  &__buttons {
    display: flex;
    gap: 6px;

    // 行内常驻按钮：电脑上没有滑动手势，策略与吊销入口必须一眼可见。
    :deep(.van-button) {
      padding: 0 10px;
    }
  }

  &__panel {
    margin-top: var(--sp-3);
    padding-top: var(--sp-3);
    border-top: 1px solid var(--border);
  }

  &__panel-actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: var(--sp-3);
  }
}
</style>
