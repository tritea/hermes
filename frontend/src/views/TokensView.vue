<script setup lang="ts">
// Token 列表（api.md 第 6 节 GET /tokens）：没有明文，只有名称、标识、
// 时间与吊销状态；吊销带确认。
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast, showConfirmDialog, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { listTokens, revokeToken } from '@/api/endpoints'
import type { TokenItem } from '@/api/schema'
import { formatDate } from '@/utils/format'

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
    <van-nav-bar :title="t('tokens.title')" left-arrow>
      <template #right>
        <router-link to="/tokens/new">
          <van-button size="small" plain type="primary" data-testid="token-new-link">{{ t('tokens.create') }}</van-button>
        </router-link>
      </template>
    </van-nav-bar>

    <van-loading v-if="loading && !loaded" class="tokens-page__loading" />
    <van-empty v-else-if="loaded && items.length === 0" data-testid="tokens-empty" :description="t('tokens.listEmpty')" />
    <div v-else class="tokens-page__list" data-testid="tokens-list">
      <van-cell v-for="item in items" :key="item.id" class="tokens-page__row">
        <template #title>
          <span class="tokens-page__name">{{ item.name }}</span>
          <van-tag v-if="item.revoked_at !== null" type="danger" class="tokens-page__tag">{{ t('tokens.revoked') }}</van-tag>
        </template>
        <template #label>
          <span class="tokens-page__meta">
            {{ t('tokens.createdAt') }} {{ formatDate(item.created_at) }} ·
            {{ item.last_used_at === null ? t('tokens.neverUsed') : `${t('tokens.lastUsedAt')} ${formatDate(item.last_used_at)}` }}
          </span>
          <span class="tokens-page__meta tokens-page__meta--mono">{{ item.public_id }}</span>
        </template>
        <template #value>
          <van-button
            v-if="item.revoked_at === null"
            size="small"
            plain
            type="danger"
            class="tokens-page__revoke"
            :data-testid="`revoke-${item.public_id}`"
            @click="revoke(item)"
          >
            {{ t('tokens.revoke') }}
          </van-button>
        </template>
      </van-cell>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.tokens-page {
  padding-bottom: 60px;

  &__loading {
    padding: 32px;
    text-align: center;
  }

  &__name {
    font-weight: 600;
    margin-right: 8px;
  }

  &__tag {
    vertical-align: middle;
  }

  &__meta {
    display: block;
    font-size: 12px;
    color: var(--van-text-color-2, #646566);

    &--mono {
      font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    }
  }

  &__revoke {
    // 行内常驻按钮：电脑上没有滑动手势，吊销入口必须一眼可见。
    margin-left: 8px;
  }
}
</style>
