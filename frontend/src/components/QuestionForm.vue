<script setup lang="ts">
// 提问类请求的问答表单（api.md 第 7 节）：按 multiSelect 渲染单选/多选，
// 全部题目都有选择后才能提交。answers 的键是问题原文，值是所选选项标签
// （多选逗号连接），与服务端 ValidateDecisionForKind 的口径一致。
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { QuestionItem } from '@/api/schema'

const props = withDefaults(
  defineProps<{
    questions: QuestionItem[]
    disabled?: boolean
  }>(),
  { disabled: false },
)

const emit = defineEmits<{
  submit: [answers: Record<string, string>]
}>()

const { t } = useI18n({ useScope: 'global' })

// 单选存标签字符串，多选存标签数组；两份状态按题目下标对齐。
const singleChoices = ref<(string | null)[]>(props.questions.map(() => null))
const multiChoices = ref<string[][]>(props.questions.map(() => []))

function singleOf(index: number): string | null {
  return singleChoices.value[index] ?? null
}

function multiOf(index: number): string[] {
  return multiChoices.value[index] ?? []
}

function setSingle(index: number, label: string): void {
  singleChoices.value = singleChoices.value.map((picked, i) => (i === index ? label : picked))
}

function setMulti(index: number, labels: string[]): void {
  multiChoices.value = multiChoices.value.map((picked, i) => (i === index ? labels : picked))
}

const allAnswered = computed<boolean>(() =>
  props.questions.every((q, index) => (q.multiSelect ? multiOf(index).length > 0 : singleOf(index) !== null)),
)

const validationError = computed<boolean>(() => !allAnswered.value)

// buildAnswers 组装 answers：键是问题原文，值是标签（多选逗号连接）。
// 键冲突（同名问题）时服务端会按校验拒绝，这里原样提交。
function buildAnswers(): Record<string, string> {
  const answers: Record<string, string> = {}
  props.questions.forEach((q, index) => {
    answers[q.question] = q.multiSelect ? multiOf(index).join(',') : (singleOf(index) ?? '')
  })
  return answers
}

function submit(): void {
  if (props.disabled || !allAnswered.value) return
  emit('submit', buildAnswers())
}
</script>

<template>
  <div class="question-form" data-testid="question-form">
    <section v-for="(question, index) in props.questions" :key="index" class="question-form__item" :data-testid="`question-${index}`">
      <h3 class="question-form__title">{{ question.question }}</h3>
      <p class="question-form__hint">{{ question.multiSelect ? t('questions.multiHint') : t('questions.singleHint') }}</p>

      <van-checkbox-group
        v-if="question.multiSelect"
        :model-value="multiOf(index)"
        @update:model-value="(labels: string[]) => setMulti(index, labels)"
      >
        <van-checkbox
          v-for="option in question.options"
          :key="option.label"
          :name="option.label"
          :disabled="props.disabled"
          class="question-form__option-row"
          :data-testid="`option-${index}-${option.label}`"
        >
          <span class="question-form__option">{{ option.label }}</span>
          <span v-if="option.description !== undefined" class="question-form__desc">{{ option.description }}</span>
        </van-checkbox>
      </van-checkbox-group>

      <van-radio-group
        v-else
        :model-value="singleOf(index) ?? ''"
        @update:model-value="(label: string) => setSingle(index, label)"
      >
        <van-radio
          v-for="option in question.options"
          :key="option.label"
          :name="option.label"
          :disabled="props.disabled"
          class="question-form__option-row"
          :data-testid="`option-${index}-${option.label}`"
        >
          <span class="question-form__option">{{ option.label }}</span>
          <span v-if="option.description !== undefined" class="question-form__desc">{{ option.description }}</span>
        </van-radio>
      </van-radio-group>
    </section>

    <p v-if="validationError" class="question-form__error" data-testid="question-validation">
      {{ t('questions.needAll') }}
    </p>

    <van-button
      type="primary"
      block
      :disabled="props.disabled || !allAnswered"
      data-testid="answers-submit"
      @click="submit"
    >
      {{ t('decision.answersSubmit') }}
    </van-button>
  </div>
</template>

<style lang="scss" scoped>
.question-form {
  &__item {
    margin-bottom: var(--sp-3);
    padding: var(--sp-3);
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
  }

  &__title {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    margin: 0 0 2px;
    line-height: 1.5;
  }

  &__hint {
    font-size: var(--fs-12);
    color: var(--ink-3);
    margin: 0 0 var(--sp-2);
  }

  &__option-row {
    padding: 7px 4px;
    align-items: flex-start;

    :deep(.van-radio__label),
    :deep(.van-checkbox__label) {
      margin-left: 8px;
      flex: 1;
    }
  }

  &__option {
    display: block;
    font-size: var(--fs-14);
    color: var(--ink-1);
    line-height: 1.5;
  }

  &__desc {
    display: block;
    font-size: var(--fs-12);
    color: var(--ink-3);
    margin-top: 2px;
    white-space: pre-wrap;
  }

  &__error {
    color: var(--danger);
    font-size: var(--fs-12);
    margin: var(--sp-2) var(--sp-1);
  }
}
</style>
