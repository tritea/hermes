<script setup lang="ts">
// 创建 Token（api.md 第 6 节 POST /tokens）：名称 1–64；用途两选一（票
// 31）——本机上报（hooks，缺省，现状）或远程助手（agent，没有事件策略/
// 值守概念）；成功后把只在这次回应里出现的明文连同用途放进内存 draft
// store，跳转一次性完成页。
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { createToken } from '@/api/endpoints'
import { defaultTokenPolicy } from '@/api/schema'
import type { TokenPolicy, TokenPurpose } from '@/api/schema'
import { useTokenDraftStore } from '@/stores/tokenDraft'
import AppHeader from '@/components/AppHeader.vue'
import TokenPolicyForm from '@/components/TokenPolicyForm.vue'

const NAME_MAX = 64

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()
const draft = useTokenDraftStore()

const name = ref('')
const submitting = ref(false)
// 用途（票 31）：缺省本机上报，与既有行为完全一致。
const purpose = ref<TokenPurpose>('hooks')
// 策略随创建一起提交：缺省值守关闭、全部事件接入、挂起 60 秒（ADR-0007）。
const policy = ref<TokenPolicy>(defaultTokenPolicy())

const nameValid = computed<boolean>(() => {
  const trimmed = name.value.trim()
  return trimmed.length >= 1 && trimmed.length <= NAME_MAX
})

function setPurpose(value: TokenPurpose): void {
  purpose.value = value
}

async function submit(): Promise<void> {
  if (submitting.value) return
  if (!nameValid.value) {
    showToast(t('tokens.nameRule'))
    return
  }
  submitting.value = true
  try {
    // 远程助手码没有事件策略/值守概念（票 31）：不带策略字段，请求体只
    // 有名称与用途；hooks 码照常带策略，行为与现状一致。
    const created = await createToken(name.value.trim(), purpose.value === 'agent' ? {} : policy.value, purpose.value)
    draft.set(created, purpose.value)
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
        <!-- 用途选择（票 31）：两个互斥选项；点整行或右侧圆点都改选择。 -->
        <div class="token-new__purpose">
          <h2 class="section-title">{{ t('tokens.purposeTitle') }}</h2>
          <van-radio-group v-model="purpose">
            <van-cell-group inset>
              <van-cell
                clickable
                data-testid="purpose-hooks"
                class="token-new__purpose-option"
                :class="{ 'token-new__purpose-option--active': purpose === 'hooks' }"
                @click="setPurpose('hooks')"
              >
                <template #title>
                  <span class="token-new__purpose-name">{{ t('tokens.purposeHooks') }}</span>
                </template>
                <template #label>
                  <span class="token-new__purpose-hint">{{ t('tokens.purposeHooksHint') }}</span>
                </template>
                <template #right-icon>
                  <van-radio name="hooks" />
                </template>
              </van-cell>
              <van-cell
                clickable
                data-testid="purpose-agent"
                class="token-new__purpose-option"
                :class="{ 'token-new__purpose-option--active': purpose === 'agent' }"
                @click="setPurpose('agent')"
              >
                <template #title>
                  <span class="token-new__purpose-name">{{ t('tokens.purposeAgent') }}</span>
                </template>
                <template #label>
                  <span class="token-new__purpose-hint">{{ t('tokens.purposeAgentHint') }}</span>
                </template>
                <template #right-icon>
                  <van-radio name="agent" />
                </template>
              </van-cell>
            </van-cell-group>
          </van-radio-group>
        </div>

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

        <!-- hook 专属策略（值守/事件接入）只对本机上报有意义（票 31）：
             选远程助手时整体收起，agent 码请求体也不带这些字段。 -->
        <div v-if="purpose === 'hooks'" class="token-new__policy">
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

  // 用途选择（票 31）：整行可点；选中的选项用描边与强调色标出。
  &__purpose {
    margin-bottom: var(--sp-4);
  }

  &__purpose-option {
    &--active {
      :deep(.token-new__purpose-name) {
        color: var(--accent-strong);
        font-weight: 600;
      }
    }
  }

  &__purpose-name {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
  }

  &__purpose-hint {
    display: block;
    font-size: var(--fs-12);
    line-height: 1.55;
    color: var(--ink-3);
  }

  &__actions {
    margin-top: var(--sp-5);
  }
}
</style>
