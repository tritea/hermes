<script setup lang="ts">
// 请求正文渲染（system-design 第 7 节“请求详情”）：完整工具输入用等宽
// 字体、纯文本、可折叠地完整显示，不截断；Bash 请求把命令与模型给的
// 描述分开显示，描述明确标注为模型所写；计划显示全文；提问类的表单在
// QuestionForm 里，这里只在正文解析失败时退回原样 JSON。
// 视觉：命令是暗面代码卡，头部带小标签与复制按钮。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { showSuccessToast, showToast } from 'vant'
import { parseContentView, viewKindOf } from '@/api/requestContent'
import type { RequestDetail } from '@/api/schema'
import { copyText } from '@/utils/format'
import CollapsibleBlock from '@/components/CollapsibleBlock.vue'

const props = defineProps<{ detail: RequestDetail }>()

const { t } = useI18n({ useScope: 'global' })

const view = computed(() => parseContentView(props.detail.kind, props.detail.content))
const kind = computed(() => viewKindOf(props.detail.kind))
const hasRaw = computed(() => view.value.rawText !== '')

// copyCommand 复制命令原文（纯文本，即所复制内容本身）。
async function copyCommand(): Promise<void> {
  const command = view.value.permission?.bash?.command ?? ''
  if (command === '') return
  const ok = await copyText(command)
  if (ok) showSuccessToast(t('common.copied'))
  else showToast(t('common.copyFailed'))
}
</script>

<template>
  <div class="request-content" data-testid="request-content">
    <template v-if="kind === 'permission' && view.permission?.bash !== null && view.permission?.bash !== undefined">
      <div class="request-content__section">
        <div class="code-card">
          <div class="code-card__head">
            <span class="code-card__label">{{ t('request.commandLabel') }}</span>
            <button type="button" class="code-card__copy" data-testid="copy-command" @click="copyCommand">
              {{ t('common.copy') }}
            </button>
          </div>
          <pre class="mono-text">{{ view.permission.bash.command }}</pre>
        </div>
      </div>
      <div v-if="view.permission.bash.description !== null" class="request-content__section" data-testid="model-description">
        <div class="request-content__label">
          {{ t('request.modelDescription') }}
          <span class="request-content__hint">{{ t('request.modelDescriptionHint') }}</span>
        </div>
        <pre class="mono-text">{{ view.permission.bash.description }}</pre>
      </div>
      <CollapsibleBlock v-if="hasRaw" :title="t('request.fullInput')">
        <pre class="mono-text">{{ view.permission.rawText }}</pre>
      </CollapsibleBlock>
    </template>

    <template v-else-if="kind === 'plan' && view.plan !== null">
      <div class="request-content__section">
        <div class="request-content__label">{{ t('request.planLabel') }}</div>
        <pre class="mono-text">{{ view.plan }}</pre>
      </div>
    </template>

    <template v-else-if="hasRaw">
      <!-- 提问类正文交给 QuestionForm；这里覆盖解析失败与未知形态 -->
      <CollapsibleBlock :title="t('request.fullInput')" :default-open="kind !== 'question'">
        <pre class="mono-text">{{ view.rawText }}</pre>
      </CollapsibleBlock>
    </template>
  </div>
</template>

<style lang="scss" scoped>
.request-content {
  &__section {
    margin: var(--sp-2) 0;
  }

  &__label {
    font-size: var(--fs-13);
    font-weight: 600;
    color: var(--ink-1);
    margin-bottom: var(--sp-1);
  }

  &__hint {
    font-size: var(--fs-12);
    font-weight: 400;
    color: var(--ink-3);
    margin-left: 6px;
  }
}
</style>
