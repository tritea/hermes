<script setup lang="ts">
// 对话树的容器（票 55，spec 决策 65）：加载用骨架屏（不再转圈）、空态
// “图标 + 一句话 + 新对话按钮”、然后是递归的文件夹段。整棵树是唯一的
// 滚动容器（票 45：滚到文件夹末尾能继续往下翻，分页续取挂在 scroll 上）。
// 纯展示：段数据由侧栏装配，动作只上抛。
import { useI18n } from 'vue-i18n'
import type { SidebarRowView, TreeSection } from '@/components/chatSidebarModel'
import ChatEmptyHint from '@/components/ChatEmptyHint.vue'
import ChatFolderNode from '@/components/ChatFolderNode.vue'

defineProps<{
  sections: readonly TreeSection[]
  // loading 首页还在拉（骨架屏，票 55：加载用骨架屏不用转圈）。
  loading: boolean
  // local 本机对话页签（审查⑩）：空态换本机文案、不给“新对话”（那是
  // 远程新建面板的入口）。
  local: boolean
  currentId: string
  stoppingIds: ReadonlySet<string>
  // endingIds 结束在途的行 ID 集合（票 60），层层下传。
  endingIds: ReadonlySet<string>
}>()

const emit = defineEmits<{
  toggle: [path: string]
  open: [row: SidebarRowView, folderPath: string]
  stop: [row: SidebarRowView]
  end: [row: SidebarRowView]
  loadMore: [path: string]
  scroll: [event: Event]
  newConversation: []
}>()

const { t } = useI18n({ useScope: 'global' })
</script>

<template>
  <div class="chat-tree" data-testid="chat-tree" @scroll.passive="emit('scroll', $event)">
    <!-- 骨架屏（票 55）：几根宽度渐变的骨条，减少动态效果下静止。 -->
    <div v-if="loading" class="chat-tree__skeleton" data-testid="chat-tree-loading" aria-hidden="true">
      <span v-for="i in 7" :key="i" class="chat-tree__bone" :style="{ width: `${88 - (i % 3) * 14}%` }"></span>
    </div>

    <!-- 空态（票 55）：远程对话页签给“这台电脑还没有对话 + 新对话”；
         本机页签（审查⑩）换本机文案、不给新建远程入口。 -->
    <ChatEmptyHint
      v-else-if="sections.length === 0"
      :text="local ? t('chatSidebar.emptyLocal') : t('chatSidebar.emptyComputer')"
      data-testid="chat-list-empty"
    >
      <van-button
        v-if="!local"
        size="small"
        round
        plain
        type="primary"
        data-testid="chat-empty-new"
        @click="emit('newConversation')"
      >
        {{ t('chatSidebar.newConversation') }}
      </van-button>
    </ChatEmptyHint>

    <template v-else>
      <ChatFolderNode
        v-for="section in sections"
        :key="section.key"
        :section="section"
        :depth="0"
        :current-id="currentId"
        :stopping-ids="stoppingIds"
        :ending-ids="endingIds"
        @toggle="(path: string) => emit('toggle', path)"
        @open="(row: SidebarRowView, path: string) => emit('open', row, path)"
        @stop="(row: SidebarRowView) => emit('stop', row)"
        @end="(row: SidebarRowView) => emit('end', row)"
        @load-more="(path: string) => emit('loadMore', path)"
      />
    </template>
  </div>
</template>

<style lang="scss" scoped>
// 树容器（票 45 能力保留）：整棵树唯一的滚动容器，滚动到底触发续页。
.chat-tree {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  // 行按容器宽度取舍次要元信息（窄侧栏里标题优先，见 ChatSidebarRow）。
  container-type: inline-size;
  // 底部让位（票 55 修复）：最后一屏的行要能滚到手机标签栏上方（旧形态
  // 就留了这段）；桌面没有标签栏，多出的留白同样不碍事。
  padding: var(--sp-2) var(--sp-2) calc(var(--tabbar-height) + var(--sp-3));

  // 可见的细滚动条（与消息流同口径）：桌面端能看出还有多少内容。
  scrollbar-width: thin;
  scrollbar-color: var(--border-strong) transparent;

  &::-webkit-scrollbar {
    width: 6px;
    height: 6px;
  }

  &::-webkit-scrollbar-track {
    background: transparent;
  }

  &::-webkit-scrollbar-thumb {
    border-radius: 999px;
    background: var(--border-strong);

    &:hover {
      background: var(--ink-3);
    }
  }

  // 骨架屏（票 55）：淡灰骨条，1.2s 呼吸；减少动态效果下静止。
  &__skeleton {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-2);
  }

  &__bone {
    height: 16px;
    border-radius: var(--radius-sm);
    background: var(--surface-2);
    position: relative;
    overflow: hidden;

    &::after {
      content: '';
      position: absolute;
      inset: 0;
      background: linear-gradient(90deg, transparent, var(--border), transparent);
      animation: chat-tree-shimmer 1.2s var(--ease) infinite;
    }
  }
}

@keyframes chat-tree-shimmer {
  from {
    transform: translateX(-100%);
  }
  to {
    transform: translateX(100%);
  }
}

@media (prefers-reduced-motion: reduce) {
  .chat-tree__bone::after {
    animation: none;
  }
}
</style>
