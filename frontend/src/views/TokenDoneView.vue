<script setup lang="ts">
// 创建完成的一次性页面（system-design 第 7 节 /tokens/:id/done）：明文
// 只在这里显示一次，带复制按钮；hook 配置模板用明文替换 Bearer __TOKEN__
// 后整体展示，可一键复制；两段配置说明照服务端给的文字展示。渲染后
// 立即从内存清除明文，刷新页面即不可再看。
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast, showSuccessToast } from 'vant'
import { getHookConfig } from '@/api/endpoints'
import { renderHookConfig } from '@/api/hookConfig'
import type { HookConfig } from '@/api/schema'
import { copyText } from '@/utils/format'
import CollapsibleBlock from '@/components/CollapsibleBlock.vue'
import { useTokenDraftStore } from '@/stores/tokenDraft'

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()
const draftStore = useTokenDraftStore()

const tokenID = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))
const plaintext = ref('')
const tokenName = ref('')
const config = ref<HookConfig | null>(null)

const configText = computed(() => (config.value === null ? '' : renderHookConfig(config.value, plaintext.value)))

onMounted(async () => {
  const draft = draftStore.take(tokenID.value)
  if (draft === null) return // 明文只显示一次：刷新后不再可得
  plaintext.value = draft.token
  tokenName.value = draft.name
  try {
    config.value = await getHookConfig()
  } catch {
    // 模板拉取失败不阻断明文展示，用户可以手动复制明文。
  }
})

async function copyToken(): Promise<void> {
  await copy(plaintext.value)
}

async function copyConfig(): Promise<void> {
  await copy(configText.value)
}

async function copy(text: string): Promise<void> {
  const ok = await copyText(text)
  if (ok) showSuccessToast(t('common.copied'))
  else showToast(t('common.copyFailed'))
}

function goBack(): void {
  router.replace('/tokens')
}
</script>

<template>
  <div class="token-done">
    <van-nav-bar :title="t('tokens.doneTitle')" left-arrow @click-left="goBack" />

    <template v-if="plaintext !== ''">
      <div class="token-done__section">
        <div class="token-done__label" data-testid="token-plaintext-label">
          {{ t('tokens.plaintextLabel') }}
          <span v-if="tokenName !== ''">（{{ tokenName }}）</span>
        </div>
        <div class="token-done__plaintext">
          <code class="mono-text" data-testid="token-plaintext">{{ plaintext }}</code>
          <van-button size="small" plain type="primary" data-testid="copy-token" @click="copyToken">
            {{ t('common.copy') }}
          </van-button>
        </div>
        <p class="token-done__warning">{{ t('tokens.plaintextOnce') }}</p>
      </div>

      <div class="token-done__section">
        <div class="token-done__label">{{ t('tokens.instrUserTitle') }}</div>
        <p class="token-done__instr">{{ config?.instructions.user ?? '—' }}</p>
        <div class="token-done__label">{{ t('tokens.instrProjectTitle') }}</div>
        <p class="token-done__instr">{{ config?.instructions.project ?? '—' }}</p>
      </div>

      <div v-if="configText !== ''" class="token-done__section">
        <CollapsibleBlock :title="t('tokens.configLabel')" :default-open="true">
          <pre class="mono-text" data-testid="hook-config">{{ configText }}</pre>
        </CollapsibleBlock>
        <van-button block plain type="primary" data-testid="copy-config" @click="copyConfig">
          {{ t('common.copy') }} · {{ t('tokens.configLabel') }}
        </van-button>
      </div>
    </template>

    <van-empty v-else data-testid="token-draft-missing" :description="t('tokens.draftMissing')">
      <van-button size="small" plain to="/tokens">{{ t('tokens.backToList') }}</van-button>
    </van-empty>
  </div>
</template>

<style lang="scss" scoped>
.token-done {
  padding-bottom: 32px;

  &__section {
    padding: 8px 12px;
  }

  &__label {
    font-size: 13px;
    font-weight: 600;
    margin: 8px 0 4px;
  }

  &__plaintext {
    display: flex;
    align-items: center;
    gap: 8px;

    code {
      flex: 1;
      word-break: break-all;
      background: var(--van-background, #f7f8fa);
      padding: 8px;
      border-radius: 6px;
    }
  }

  &__warning {
    font-size: 12px;
    color: var(--van-danger-color, #ee0a24);
    margin: 6px 0;
  }

  &__instr {
    font-size: 13px;
    color: var(--van-text-color-2, #646566);
    margin: 0 0 8px;
    white-space: pre-wrap;
  }
}
</style>
