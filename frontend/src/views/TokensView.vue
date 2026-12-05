<script setup lang="ts">
// Token 列表（api.md 第 6 节 GET /tokens）：没有明文，只有名称、标识、
// 时间与吊销状态；吊销带确认。行首是名称首字的圆角方块头像。
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast, showConfirmDialog, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { listTokens, revokeToken } from '@/api/endpoints'
import type { TokenItem } from '@/api/schema'
import { formatDate } from '@/utils/format'
import AppHeader from '@/components/AppHeader.vue'

const { t } = useI18n({ useScope: 'global' })

const items = ref<TokenItem[]>([])
const loading = ref(false)
const loaded = ref(false)

onMounted(() => {
  refresh().catch(() => undefined)
})

async function refresh(): Promise<void> {
  loading.value = true
  try {
    items.value = await listTokens()
    loaded.value = true
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  } finally {
    loading.value = false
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
        <span class="token-row__avatar" aria-hidden="true">{{ initialOf(item.name) }}</span>
        <div class="token-row__main">
          <div class="token-row__name-row">
            <span class="token-row__name">{{ item.name }}</span>
            <span v-if="item.revoked_at !== null" class="token-row__tag">{{ t('tokens.revoked') }}</span>
          </div>
          <span class="token-row__meta tabular">
            {{ t('tokens.createdAt') }} {{ formatDate(item.created_at) }} ·
            {{ item.last_used_at === null ? t('tokens.neverUsed') : `${t('tokens.lastUsedAt')} ${formatDate(item.last_used_at)}` }}
          </span>
          <span class="token-row__meta token-row__meta--mono">{{ item.public_id }}</span>
        </div>
        <van-button
          v-if="item.revoked_at === null"
          size="small"
          plain
          round
          type="danger"
          class="token-row__revoke"
          :data-testid="`revoke-${item.public_id}`"
          @click="revoke(item)"
        >
          {{ t('tokens.revoke') }}
        </van-button>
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
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: var(--sp-3) var(--sp-4);

  &--revoked {
    opacity: 0.62;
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

  &__revoke {
    // 行内常驻按钮：电脑上没有滑动手势，吊销入口必须一眼可见。
    flex-shrink: 0;
  }
}
</style>
