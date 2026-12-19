<script setup lang="ts">
// 置顶组“打开着的对话”（票 60，spec 决策 67）：这台电脑（选中助手）上
// 还占着进程的远程对话平铺在树的最上面——运行中/等你确认在前、空闲在后
// （空闲的也占并发名额，直到被“结束”），组头标条数，不折叠。行解剖复用
// ChatSidebarRow：活跃行 ■ 停止这一轮 + 结束，空闲行只有结束（endable 恒
// 真）。纯展示：数据与动作由侧栏提供（open/stop/end 只上抛）；没有打开
// 着的对话时整组不渲染（v-if 由侧栏决定）。
import { useI18n } from 'vue-i18n'
import type { SidebarRowView } from '@/components/chatSidebarModel'
import ChatSidebarRow from '@/components/ChatSidebarRow.vue'

defineProps<{
  rows: readonly SidebarRowView[]
  // currentId 当前打开的会话行 ID（已知行高亮）。
  currentId: string
  // stoppingIds 停止在途/已落定的行（■ 的 busy 态）。
  stoppingIds: ReadonlySet<string>
  // endingIds 结束在途的行（结束键禁用防重复）。
  endingIds: ReadonlySet<string>
}>()

const emit = defineEmits<{
  open: [row: SidebarRowView]
  stop: [row: SidebarRowView]
  end: [row: SidebarRowView]
}>()

const { t } = useI18n({ useScope: 'global' })
</script>

<template>
  <section class="chat-open" data-testid="chat-open-group">
    <h2 class="chat-open__title">
      {{ t('chatEnd.openTitle') }}
      <span class="chat-open__count tabular" data-testid="chat-open-count">{{ rows.length }}</span>
    </h2>
    <div class="chat-open__rows">
      <!-- 行的 testid 用 chat-open-row：组里的行不进树的按名查找（树的
           行数断言与组互不干扰）。 -->
      <ChatSidebarRow
        v-for="row in rows"
        :key="row.key"
        :row="row"
        :current="row.kind === 'known' && row.id === currentId"
        :stopping="stoppingIds.has(row.id)"
        :ending="endingIds.has(row.id)"
        :endable="true"
        testid="chat-open-row"
        @open="emit('open', row)"
        @stop="emit('stop', row)"
        @end="emit('end', row)"
      />
    </div>
  </section>
</template>

<style lang="scss" scoped>
// 置顶组（票 60）：安静的分组标题 + 平铺行，底部一条细线与树分开。行列
// 表自限高度——打开着的对话太多时不把下面的树挤没（组内自己滚）；
// container-type 让行内的 @container 规则（窄侧栏元信息让位给标题）在本
// 组同样生效。
.chat-open {
  flex: none;
  container-type: inline-size;
  padding: var(--sp-2) var(--sp-2) var(--sp-1);
  border-bottom: 1px solid var(--border);

  &__title {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    margin: 0 0 var(--sp-1);
    font-size: var(--fs-12);
    font-weight: 600;
    color: var(--ink-3);
    letter-spacing: 0.02em;
  }

  &__count {
    font-weight: 600;
    font-variant-numeric: tabular-nums;
  }

  &__rows {
    max-height: 240px;
    overflow-y: auto;
    overscroll-behavior: contain;
    // 可见的细滚动条（与树同口径）。
    scrollbar-width: thin;
    scrollbar-color: var(--border-strong) transparent;

    &::-webkit-scrollbar {
      width: 6px;
    }

    &::-webkit-scrollbar-thumb {
      border-radius: 999px;
      background: var(--border-strong);
    }
  }
}
</style>
