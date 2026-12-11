<script setup lang="ts">
// Markdown 正文块（票 04）：把不可信文本渲染成 markdown 的小组件。全站
// 的 v-html 只许经 renderMarkdown 一条消毒通道（marked 解析 + DOMPurify
// 白名单，见 notices/markdown.ts；远程会话的消息正文与提醒正文同属机器
// 产出的不可信内容）。本组件因此进入 sourceScan 的 v-html 白名单，绑定
// 名固定为 renderedBody——扫描测试按绑定字面量逐文件校验。
import { computed } from 'vue'
import { renderMarkdown } from '@/notices/markdown'

const props = defineProps<{ text: string }>()

// renderedBody 是唯一的 HTML 出口：原文（props.text）永远不直接进模板。
const renderedBody = computed(() => renderMarkdown(props.text))
</script>

<template>
  <div class="markdown-body" v-html="renderedBody" />
</template>

<style lang="scss" scoped>
// markdown 版式：v-html 内容没有 scoped 属性，内部元素一律走 :deep()。
// 与提醒详情的正文版式同一套间距与配色，作为可复用的基准形态。
.markdown-body {
  // 长 URL / 长单词在气泡内折行，不撑宽父级（会话气泡是 flex 子项，
  // min-width: 0 才能让内容真正换行）。
  min-width: 0;
  line-height: 1.6;
  word-break: break-word;
  overflow-wrap: anywhere;
  white-space: normal;

  :deep(p) {
    margin: 0 0 var(--sp-2);

    &:last-child {
      margin-bottom: 0;
    }
  }

  :deep(h1),
  :deep(h2),
  :deep(h3),
  :deep(h4),
  :deep(h5),
  :deep(h6) {
    margin: var(--sp-3) 0 var(--sp-2);
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);

    &:first-child {
      margin-top: 0;
    }
  }

  :deep(h1),
  :deep(h2) {
    font-size: var(--fs-16);
  }

  :deep(ul),
  :deep(ol) {
    margin: 0 0 var(--sp-2);
    padding-left: 20px;
  }

  // 块级内容全宽渲染（ui 评审修复 2）：assistant 气泡是 shrink-to-fit，
  // 列表/代码块/引用/表格按内容宽排会把气泡收成窄列——统一铺满气泡宽，
  // 气泡自身的 min-width 地板保证窄内容也有一块可读的宽度。
  :deep(ol),
  :deep(ul),
  :deep(pre),
  :deep(blockquote),
  :deep(table) {
    width: 100%;
  }

  :deep(li) {
    margin: 2px 0;
  }

  :deep(code) {
    padding: 1px 5px;
    border-radius: var(--radius-sm);
    background: var(--code-bg);
    color: var(--code-text);
    font-family: var(--font-mono);
    font-size: var(--fs-12);
  }

  :deep(pre) {
    max-width: 100%;
    margin: 0 0 var(--sp-2);
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--code-bg);
    // 代码块自身横向滚动，不撑破气泡。
    overflow-x: auto;

    code {
      padding: 0;
      background: none;
    }
  }

  :deep(blockquote) {
    margin: 0 0 var(--sp-2);
    padding-left: var(--sp-3);
    border-left: 3px solid var(--border-strong);
    color: var(--ink-2);
  }

  :deep(a) {
    color: var(--accent-strong);
    // 裸长链接按字符折行。
    overflow-wrap: anywhere;
    word-break: break-word;
  }

  :deep(table) {
    border-collapse: collapse;
    max-width: 100%;

    th,
    td {
      padding: 4px 8px;
      border: 1px solid var(--border);
    }
  }
}
</style>
