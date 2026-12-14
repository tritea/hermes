<script setup lang="ts">
// 创建完成的一次性页面（system-design 第 7 节 /tokens/:id/done）：明文
// 只在这里显示一次，带复制按钮；hook 配置模板用明文替换 Bearer __TOKEN__
// 后整体展示，可一键复制；配置说明照服务端给的文字展示，附加提醒事件
// （票 P2-02）默认不勾选，勾选后重新拉模板。远程助手码（票 31）没有
// hook 配置流程：只显示“填进本机配置文件并完成设备配对”的专用提示。
// 渲染后立即从内存清除明文，刷新页面即不可再看。
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast, showSuccessToast } from 'vant'
import { getHookConfig } from '@/api/endpoints'
import { renderHookConfig } from '@/api/hookConfig'
import type { HookConfig } from '@/api/schema'
import { copyText } from '@/utils/format'
import AppHeader from '@/components/AppHeader.vue'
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
// 用途来自创建页随草稿附带（票 31）：远程助手码收起全部 hook 专属区块。
const isAgent = ref(false)

// 附加提醒事件（票 P2-02）：默认都不勾选；勾选后重新拉模板，把对应事件
// 写进配置。它们只提醒、不能远程决策（说明文字来自服务端 instructions）。
const stopFailureEnabled = ref(false)
const notificationEnabled = ref(false)
const extras = computed(() => {
  const keys: string[] = []
  if (stopFailureEnabled.value) keys.push('stop-failure')
  if (notificationEnabled.value) keys.push('notification')
  return keys
})

const configText = computed(() => (config.value === null ? '' : renderHookConfig(config.value, plaintext.value)))

async function loadConfig(): Promise<void> {
  try {
    config.value = await getHookConfig(extras.value)
  } catch {
    // 模板拉取失败不阻断明文展示，用户可以手动复制明文。
  }
}

onMounted(async () => {
  const draft = draftStore.take(tokenID.value)
  if (draft === null) return // 明文只显示一次：刷新后不再可得
  plaintext.value = draft.token
  tokenName.value = draft.name
  // 远程助手码没有 hook 配置模板可拉（票 31）：跳过模板请求。
  isAgent.value = draft.purpose === 'agent'
  if (!isAgent.value) await loadConfig()
})

watch([stopFailureEnabled, notificationEnabled], () => {
  loadConfig().catch(() => undefined)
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
    <AppHeader :title="t('tokens.doneTitle')" back @back="goBack" />

    <template v-if="plaintext !== ''">
      <div class="token-done__body">
        <!-- 成功头图：CSS 画的完成勾 -->
        <div class="token-done__hero">
          <span class="token-done__check" aria-hidden="true">
            <svg viewBox="0 0 48 48" fill="none">
              <path d="M13 25.5l7.5 7.5L35 17.5" class="token-done__check-path" />
            </svg>
          </span>
          <h1 class="token-done__title">{{ t('tokens.doneTitle') }}</h1>
          <p v-if="tokenName !== ''" class="token-done__sub">{{ tokenName }}</p>
        </div>

        <div class="token-done__section">
          <div class="token-done__label" data-testid="token-plaintext-label">{{ t('tokens.plaintextLabel') }}</div>
          <div class="code-card">
            <div class="code-card__head">
              <span class="code-card__label" v-if="tokenName !== ''">{{ tokenName }}</span>
              <span class="code-card__label" v-else>{{ t('tokens.plaintextFallback') }}</span>
              <button type="button" class="code-card__copy" data-testid="copy-token" @click="copyToken">
                {{ t('common.copy') }}
              </button>
            </div>
            <code class="mono-text token-done__plaintext" data-testid="token-plaintext">{{ plaintext }}</code>
          </div>
          <div class="token-done__callout" data-testid="token-once-warning">
            <van-icon name="warning-o" class="token-done__callout-icon" />
            <span>{{ t('tokens.plaintextOnce') }}</span>
          </div>
        </div>

        <!-- 远程助手码（票 31）：没有 hook 配置流程，提示填进本机的远程
             助手配置文件，并按说明在网页完成设备配对。 -->
        <div v-if="isAgent" class="token-done__section">
          <div class="token-done__callout token-done__callout--agent" data-testid="token-agent-hint">
            <van-icon name="info-o" class="token-done__callout-icon" />
            <span>{{ t('tokens.doneAgentHint') }}</span>
          </div>
        </div>

        <template v-else>
          <div class="token-done__section">
            <div class="token-done__label">{{ t('tokens.instrUserTitle') }}</div>
            <p class="token-done__instr">{{ config?.instructions.user ?? '—' }}</p>
            <div class="token-done__label">{{ t('tokens.instrProjectTitle') }}</div>
            <p class="token-done__instr">{{ config?.instructions.project ?? '—' }}</p>
          </div>

          <!-- 附加提醒事件（票 P2-02）：默认不勾选，勾选后模板才包含 -->
          <div class="token-done__section" data-testid="hook-config-extras">
            <div class="token-done__label">{{ t('tokens.extrasTitle') }}</div>
            <van-checkbox
              v-model="stopFailureEnabled"
              shape="square"
              class="token-done__extra"
              data-testid="extra-stop-failure"
            >
              {{ t('tokens.eventStopFailure') }}
            </van-checkbox>
            <van-checkbox
              v-model="notificationEnabled"
              shape="square"
              class="token-done__extra"
              data-testid="extra-notification"
            >
              {{ t('tokens.eventNotification') }}
            </van-checkbox>
            <p class="token-done__instr">{{ config?.instructions.extras ?? t('tokens.extrasHint') }}</p>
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
      </div>
    </template>

    <van-empty v-else data-testid="token-draft-missing" :description="t('tokens.draftMissing')">
      <van-button size="small" plain type="primary" to="/tokens">{{ t('tokens.backToList') }}</van-button>
    </van-empty>
  </div>
</template>

<style lang="scss" scoped>
.token-done {
  padding-bottom: var(--sp-6);

  &__body {
    padding: var(--sp-4) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
  }

  &__hero {
    display: flex;
    flex-direction: column;
    align-items: center;
    padding: var(--sp-4) 0 var(--sp-5);
    text-align: center;
  }

  // CSS/SVG 完成勾：外圈成功色圆底，描边勾有划入动画。
  &__check {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 64px;
    height: 64px;
    border-radius: 50%;
    background: var(--success-tint);

    svg {
      width: 34px;
      height: 34px;
    }
  }

  &__check-path {
    stroke: var(--success);
    stroke-width: 5;
    stroke-linecap: round;
    stroke-linejoin: round;
    stroke-dasharray: 40;
    stroke-dashoffset: 0;
    animation: token-check 0.45s var(--ease) both;
  }

  &__title {
    font-size: var(--fs-20);
    font-weight: 700;
    color: var(--ink-1);
    margin: var(--sp-3) 0 0;
  }

  &__sub {
    margin: 4px 0 0;
    font-size: var(--fs-13);
    color: var(--ink-3);
  }

  &__section {
    margin-bottom: var(--sp-4);
  }

  &__label {
    font-size: var(--fs-13);
    font-weight: 600;
    color: var(--ink-2);
    margin: 0 0 var(--sp-2);
  }

  &__plaintext {
    display: block;
    word-break: break-all;
  }

  // “只显示一次”警示：暖黄 callout。
  &__callout {
    display: flex;
    align-items: flex-start;
    gap: 6px;
    margin-top: var(--sp-2);
    padding: 10px var(--sp-3);
    border-radius: var(--radius-sm);
    background: var(--warning-tint);
    color: #8a5a00;
    font-size: var(--fs-12);
    line-height: 1.55;
  }

  &__callout-icon {
    flex-shrink: 0;
    margin-top: 2px;
    color: var(--warning);
    font-size: 14px;
  }

  // 远程助手码的提示（票 31）：强调色，区别于“只显示一次”的暖黄警示。
  &__callout--agent {
    background: var(--accent-tint);
    color: var(--ink-2);

    .token-done__callout-icon {
      color: var(--accent-strong);
    }
  }

  &__instr {
    font-size: var(--fs-13);
    line-height: 1.6;
    color: var(--ink-2);
    margin: 0 0 var(--sp-4);
    white-space: pre-wrap;
  }

  // 附加提醒事件的勾选项（票 P2-02）。
  &__extra {
    display: flex;
    margin: 0 0 var(--sp-2);
    font-size: var(--fs-13);
    color: var(--ink-1);
  }
}

@keyframes token-check {
  from {
    stroke-dashoffset: 40;
  }

  to {
    stroke-dashoffset: 0;
  }
}
</style>
