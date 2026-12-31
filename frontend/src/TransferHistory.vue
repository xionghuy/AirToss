<script setup lang="ts">
import { ref, watch } from 'vue'
import { ArrowDownToLine, ArrowUpFromLine, FolderInput, X } from 'lucide-vue-next'
import { desktop, runtime, size, type TransferHistory } from './api'

const emit = defineEmits<{ tell: [value: unknown] }>()
const open = ref(false)
const history = ref<TransferHistory>({ items: [], unsaved: false })
const confirmClear = ref(false)
let query = 0

type HistoryItem = TransferHistory['items'][number]
function resultLabel(t: HistoryItem) {
  if (t.kind !== '下载' || t.result === '已完成') return t.result
  if (t.result === '失败') return '发送失败'
  const label = t.result === '分段发送' ? '分段发送' : '已发送'
  const total = t.total && t.total > t.bytes ? ` / ${size(t.total)}` : ''
  return `${label} ${size(t.bytes)}${total}`
}
async function loadHistory() {
  const id = ++query
  try {
    const records = await desktop!.History()
    if (id === query) history.value = records
  } catch (e) {
    emit('tell', e)
  }
}
async function clear() {
  if (!confirmClear.value) {
    confirmClear.value = true
    return
  }
  confirmClear.value = false
  try {
    await desktop!.ClearHistory()
    await loadHistory()
  } catch (e) {
    emit('tell', e)
  }
}
watch(open, (visible, _, onCleanup) => {
  if (!visible) return
  confirmClear.value = false
  void loadHistory()
  let update: number
  const off = runtime.EventsOn('history', () => {
    clearTimeout(update)
    update = window.setTimeout(loadHistory, 150)
  })
  function escape(e: KeyboardEvent) {
    if (e.key === 'Escape') open.value = false
  }
  window.addEventListener('keydown', escape)
  onCleanup(() => {
    off()
    clearTimeout(update)
    window.removeEventListener('keydown', escape)
  })
})
</script>

<template>
  <i aria-hidden="true" />
  <button class="historyAction" :aria-expanded="open" @click="open = !open">传输记录</button>
  <template v-if="open">
    <div class="panelBackdrop" @click="open = false"></div>
    <div class="panel historyPanel">
      <div class="between">
        <b>传输记录</b>
        <button v-if="history.items.length" class="clear" @click="clear">
          {{ confirmClear ? '确认清空' : '清空记录' }}
        </button>
        <button aria-label="关闭传输记录" @click="open = false"><X :size="16" /></button>
      </div>
      <small v-if="history.unsaved" class="warn">无法写入记录，最新记录仅本次可见</small>
      <small v-else>仅本机保留最近 100 条 · 已完成表示主机已发完文件</small>
      <div class="panelScroll">
        <div v-if="!history.items.length" class="noHistory">暂无传输记录</div>
        <div v-for="(t, i) in history.items" :key="i" class="row panelItem">
          <component :is="t.kind === '导入' ? FolderInput : t.kind === '上传' ? ArrowUpFromLine : ArrowDownToLine" />
          <div class="grow">
            <div class="clip" :title="t.name">{{ t.name }}</div>
            <small class="clip">
              {{ t.kind }} · {{ t.peer }}
              <template v-if="t.result === '已完成'"> · {{ size(t.total ?? t.bytes) }}</template>
              <template v-else-if="t.kind !== '下载' && t.bytes >= 0"> · {{ size(t.bytes) }}</template>
              <template v-else-if="t.result === '发送中断'"> · 中断</template>
              <template v-else-if="t.result === '失败' && t.bytes > 0"> · 已发送 {{ size(t.bytes) }}</template>
            </small>
          </div>
          <div class="result">
            <small :class="{ warn: t.result === '失败' }">{{ resultLabel(t) }}</small>
            <small :title="new Date(t.time).toLocaleString('zh-CN')">{{ new Date(t.time).toLocaleString('zh-CN',
              { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }) }}</small>
          </div>
        </div>
      </div>
    </div>
  </template>
</template>
