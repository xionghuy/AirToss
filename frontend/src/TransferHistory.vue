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
function sentInFull(t: HistoryItem) {
  // The host checks byte counts. Older successful streams may lack a total.
  return t.result === '已完成' || (t.result === '已发送' && !t.total)
}
async function locate(item: HistoryItem) {
  if (!item.fileID) return
  try {
    await desktop!.FileAction(item, 'locate', '')
  } catch (e) {
    emit('tell', e)
  }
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
      <small v-else>仅本机保留最近 100 条 · 点击新上传或导入记录定位文件</small>
      <div class="panelScroll">
        <div v-if="!history.items.length" class="noHistory">暂无传输记录</div>
        <component v-for="(t, i) in history.items" :is="t.fileID ? 'button' : 'div'" :key="i" class="row panelItem"
          :title="t.fileID ? `定位：${[t.dir, t.name].filter(Boolean).join('/')}` : undefined" @click="locate(t)">
          <component :is="t.kind === '导入' ? FolderInput : t.kind === '上传' ? ArrowUpFromLine : ArrowDownToLine" />
          <div class="grow">
            <div class="clip" :title="t.name">{{ t.name }}</div>
            <small class="clip">
              {{ t.kind }} · {{ t.peer }}
              <template v-if="(t.total ?? t.bytes) >= 0"> · {{ size(t.total ?? t.bytes) }}</template>
            </small>
          </div>
          <div class="result">
            <small v-if="t.kind === '下载'" :class="{ warn: !sentInFull(t) }">
              {{ sentInFull(t) ? '发送成功' : '发送失败' }}
            </small>
            <small v-else :class="{ warn: t.result === '失败' }">{{ t.result }}</small>
            <small :title="new Date(t.time).toLocaleString('zh-CN')">{{ new Date(t.time).toLocaleString('zh-CN',
              { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }) }}</small>
          </div>
        </component>
      </div>
    </div>
  </template>
</template>
