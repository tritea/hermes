<script setup lang="ts">
// 创建 Token（api.md 第 6 节 POST /tokens）：名称 1–64；成功后把只在
// 这次回应里出现的明文放进内存 draft store，跳转一次性完成页。
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { createToken } from '@/api/endpoints'
import { useTokenDraftStore } from '@/stores/tokenDraft'

const NAME_MAX = 64

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()
const draft = useTokenDraftStore()

const name = ref('')
const submitting = ref(false)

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
    const created = await createToken(name.value.trim())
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
    <van-nav-bar :title="t('tokens.create')" left-arrow @click-left="goBack" />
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
      <p class="token-new__hint">{{ t('tokens.nameRule') }}</p>
      <div class="token-new__actions">
        <van-button round block type="primary" native-type="submit" :loading="submitting" data-testid="token-create">
          {{ t('tokens.createBtn') }}
        </van-button>
      </div>
    </van-form>
  </div>
</template>

<style lang="scss" scoped>
.token-new {
  &__hint {
    font-size: 12px;
    color: var(--van-text-color-3, #c8c9cc);
    margin: 8px 16px;
  }

  &__actions {
    margin: 20px 16px 0;
  }
}
</style>
