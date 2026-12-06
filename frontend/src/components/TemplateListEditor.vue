<script setup lang="ts">
// 快捷文案模板编辑器（票 P2-04）：增删行与逐行编辑，最多 10 条、每条
// 200 字。加空行只改本地；失焦或删除时 emit commit，由父级整组保存。
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = withDefaults(
  defineProps<{
    modelValue: string[]
    label: string
    id: string
    max?: number
    maxLength?: number
  }>(),
  { max: 10, maxLength: 200 },
)

const emit = defineEmits<{
  'update:modelValue': [value: string[]]
  commit: []
}>()

const { t } = useI18n({ useScope: 'global' })

const rows = ref<string[]>([...props.modelValue])

// 父级保存成功（或切换）后以 props 为准；编辑中的本地值不反向覆盖 props。
watch(
  () => props.modelValue,
  (value) => {
    rows.value = [...value]
  },
)

function emitValue(next: string[]): void {
  rows.value = next
  emit('update:modelValue', next)
}

function updateRow(index: number, value: string): void {
  emitValue(rows.value.map((row, i) => (i === index ? value : row)))
}

function addRow(): void {
  if (rows.value.length >= props.max) return
  emitValue([...rows.value, ''])
}

function removeRow(index: number): void {
  emitValue(rows.value.filter((_, i) => i !== index))
  emit('commit')
}

function commit(): void {
  emit('commit')
}
</script>

<template>
  <div class="template-editor" :data-testid="`${id}-editor`">
    <div class="template-editor__head">
      <span class="template-editor__label">{{ label }}</span>
      <span class="template-editor__count tabular">{{ rows.length }}/{{ max }}</span>
    </div>
    <div v-for="(row, index) in rows" :key="index" class="template-editor__row" :data-testid="`${id}-row`">
      <van-field
        :model-value="row"
        :maxlength="maxLength"
        :placeholder="t('settings.templatePlaceholder')"
        :data-testid="`${id}-input`"
        @update:model-value="(value: string) => updateRow(index, value)"
        @blur="commit"
      />
      <button
        type="button"
        class="template-editor__remove"
        :aria-label="t('settings.removeTemplate')"
        :data-testid="`${id}-remove`"
        @click="removeRow(index)"
      >
        <van-icon name="delete-o" />
      </button>
    </div>
    <button
      type="button"
      class="template-editor__add"
      :disabled="rows.length >= max"
      :data-testid="`${id}-add`"
      @click="addRow"
    >
      + {{ t('settings.addTemplate') }}
    </button>
  </div>
</template>

<style lang="scss" scoped>
.template-editor {
  margin-bottom: var(--sp-4);

  &__head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    padding: 0 var(--sp-1) var(--sp-1);
  }

  &__label {
    font-size: var(--fs-13);
    font-weight: 600;
    color: var(--ink-1);
  }

  &__count {
    font-size: var(--fs-11);
    color: var(--ink-4);
  }

  &__row {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    margin-bottom: var(--sp-1);

    :deep(.van-cell) {
      border-radius: var(--radius-sm);
    }
  }

  &__remove {
    flex-shrink: 0;
    width: 32px;
    height: 32px;
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--ink-3);
    cursor: pointer;

    &:hover {
      color: var(--danger);
      background: var(--danger-tint);
    }
  }

  &__add {
    border: 1px dashed var(--border-strong);
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--accent-strong);
    font-size: var(--fs-12);
    padding: 6px var(--sp-3);
    cursor: pointer;

    &:disabled {
      cursor: not-allowed;
      color: var(--ink-4);
      border-color: var(--border);
    }
  }
}
</style>