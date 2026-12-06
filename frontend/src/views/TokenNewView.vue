<script setup lang="ts">
// 创建 Token（api.md 第 6 节 POST /tokens）：名称 1–64；成功后把只在
// 这次回应里出现的明文放进内存 draft store，跳转一次性完成页。
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { createToken } from '@/api/endpoints'
import { defaultTokenPolicy } from '@/api/schema'
import type { TokenPolicy } from '@/api/schema'
import { useTokenDraftStore } from '@/stores/tokenDraft'
import AppHeader from '@/components/AppHeader.vue'
import TokenPolicyForm from '@/components/TokenPolicyForm.vue'

const NAME_MAX = 64

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()
const draft = useTokenDraftStore()

const name = ref('')
const submitting = ref(false)
// 策略随创建一起提交：缺省值守关闭、全部事件接入、挂起 60 秒（ADR-0007）。
const policy = ref<TokenPolicy>(defaultTokenPolicy())

const nameValid = computed<boolean>(() => {
  const trimmed = name.value.trim()
  return trimmed.length >= 1 && trimmed.length <= NAME_MAX
})

async function submit(): Promise<void> {
  if (submitting.value) return
  if (!nameValid.value) {
    showToast(t('tokens.nameRule'))
    return
  }
  submitting.value = true
  try {
    const created = await createToken(name.value.trim(), policy.value)
    draft.set(created)
    await router.replace(`/tokens/${created.id}/done`)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('tokens.createFailed'))
  } finally {
    submitting.value = false
  }
}

function goBack(): void {
  router.push('/tokens')
}
</script>

<template>
  <div class="token-new">
    <AppHeader :title="t('tokens.create')" back @back="goBack" />

    <div class="token-new__body">
      <div class="token-new__lead">
        <div class="token-new__glyph" aria-hidden="true">{{ name.trim().charAt(0).toUpperCase() }}</div>
        <p class="token-new__hint">{{ t('tokens.nameRule') }}</p>
      </div>
      <van-form @submit="submit">
        <van-cell-group inset>
          <van-field
            v-model="name"
            name="name"
            :label="t('tokens.nameLabel')"
            maxlength="64"
            required
            clearable
            data-testid="token-name"
          />
        </van-cell-group>

        <div class="token-new__policy">
          <h2 class="section-title">{{ t('tokens.policy') }}</h2>
          <TokenPolicyForm v-model="policy" :busy="submitting" />
        </div>

        <div class="token-new__actions">
          <van-button round block type="primary" size="large" native-type="submit" :loading="submitting" data-testid="token-create">
            {{ t('tokens.createBtn') }}
          </van-button>
        </div>
      </van-form>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.token-new {
  padding-bottom: var(--sp-6);

  &__body {
    padding: var(--sp-4) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
  }

  &__lead {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    margin-bottom: var(--sp-4);
  }

  &__glyph {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 48px;
    height: 48px;
    border-radius: var(--radius-md);
    background: var(--accent-tint);
    color: var(--accent-strong);
    font-size: var(--fs-20);
    font-weight: 600;
  }

  &__hint {
    flex: 1;
    font-size: var(--fs-13);
    line-height: 1.5;
    color: var(--ink-3);
    margin: 0;
  }

  &__policy {
    margin-top: var(--sp-5);
  }

  &__actions {
    margin-top: var(--sp-5);
  }
}
</style>
