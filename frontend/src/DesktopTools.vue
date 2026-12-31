<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { ArrowDownToLine, ArrowUpFromLine, Copy, FolderInput, History, QrCode, Settings, X } from 'lucide-vue-next'
import { desktop, runtime, size, type Startup, type State, type TransferHistory } from './api'

const props = defineProps<{ state: State; preferred: string; disabled: boolean }>()
const emit = defineEmits<{ tell: [value: unknown]; copy: [url: string]; sync: [] }>()
const panel = ref<'history' | 'settings' | ''>('')
const startup = ref<Startup>()
const history = ref<TransferHistory>({ items: [], unsaved: false })
const saving = ref(false)
const confirmClear = ref(false)
const choosing = ref(false)
const now = ref(Date.now())
const settings = [
  ['enabled', '开机自启动'],
  ['tray', '启动时隐藏到托盘'],
  ['share', '启动时开启共享'],
] as const
let update: number, tick: number, query = 0

async function loadHistory() {
  const id = ++query
  try {
    const records = await desktop!.History()
    if (id === query) history.value = records
  } catch (e) {
    emit('tell', e)
  }
}
async function toggle(which: 'settings' | 'history') {
  confirmClear.value = false
  panel.value = panel.value === which ? '' : which
  if (panel.value === 'history') await loadHistory()
  if (panel.value === 'settings') {
    startup.value = undefined
    try {
      startup.value = await desktop!.Startup()
    } catch (e) {
      emit('tell', e)
    }
  }
}
async function change(key: keyof Startup) {
  if (!startup.value || saving.value) return
  const next = { ...startup.value, [key]: !startup.value[key] }
  if (!next.enabled) next.share = next.tray = false
  saving.value = true
  try {
    await desktop!.SetStartup(next)
    startup.value = next
  } catch (e) {
    emit('tell', e)
  } finally {
    saving.value = false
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
async function quickShare(dir = '', name = '') {
  if (choosing.value || props.disabled || props.state.quick) return
  panel.value = ''
  choosing.value = true
  try {
    await desktop!.QuickShare(dir, name, props.preferred)
    emit('sync')
  } catch (e) {
    emit('tell', e)
  } finally {
    choosing.value = false
  }
}
defineExpose({ quickShare })
async function closeQuick() {
  try {
    await desktop!.StopQuickShare()
    emit('sync')
  } catch (e) {
    emit('tell', e)
  }
}
watch(() => props.state.quick?.expires, expires => {
  clearInterval(tick)
  if (!expires) return
  now.value = Date.now()
  tick = window.setInterval(() => { now.value = Date.now() }, 1000)
}, { immediate: true })
function remaining(expires: number) {
  const sec = Math.max(0, Math.ceil((expires - now.value) / 1000))
  return `${Math.floor(sec / 60)}:${String(sec % 60).padStart(2, '0')}`
}
function escape(e: KeyboardEvent) {
  if (e.key !== 'Escape') return
  panel.value = ''
  if (props.state.quick) void closeQuick()
}
onMounted(() => {
  window.addEventListener('keydown', escape)
  runtime.EventsOn('history', () => {
    if (panel.value !== 'history') return
    clearTimeout(update)
    update = window.setTimeout(loadHistory, 150)
  })
})
onUnmounted(() => {
  clearTimeout(update)
  clearInterval(tick)
  window.removeEventListener('keydown', escape)
})
</script>

<template>
  <button class="quickAction" title="选择一个文件，生成临时下载二维码" :disabled="choosing || disabled"
    @click="quickShare()"><QrCode :size="17" />快速分享</button>
  <button title="传输记录" aria-label="传输记录" :aria-expanded="panel === 'history'"
    :disabled="disabled" @click="toggle('history')"><History /></button>
  <button title="设置" aria-label="设置" :aria-expanded="panel === 'settings'"
    :disabled="disabled" @click="toggle('settings')"><Settings /></button>
  <template v-if="panel">
    <div class="panelBackdrop" @click="panel = ''"></div>
    <div class="panel" :class="panel === 'history' ? 'historyPanel' : 'settingsPanel'">
      <div class="between">
        <b>{{ panel === 'settings' ? '设置' : '传输记录' }}</b>
        <button v-if="panel === 'history' && history.items.length" class="clear" @click="clear">
          {{ confirmClear ? '确认清空' : '清空记录' }}
        </button>
        <button aria-label="关闭面板" @click="panel = ''"><X :size="16" /></button>
      </div>
      <template v-if="panel === 'settings'">
        <button v-for="[key, label] in settings" :key="key" class="between setting" role="switch"
          :aria-checked="!!startup?.[key]" :disabled="saving || !startup || (key !== 'enabled' && !startup.enabled)"
          @click="change(key)">{{ label }}<span /></button>
        <div class="storage">
          <b>{{ state.portable ? '便携模式' : '程序目录不可写，使用用户目录' }}</b>
          <small>设置与传输记录保存在</small>
          <small class="clip" :title="state.storage">{{ state.storage }}</small>
        </div>
      </template>
      <template v-else>
        <small v-if="history.unsaved" class="warn">无法写入记录，最新记录仅本次可见</small>
        <small v-else>仅本机保留最近 100 条</small>
        <div class="panelScroll">
          <div v-if="!history.items.length" class="noHistory">暂无传输记录</div>
          <div v-for="(t, i) in history.items" :key="i" class="row panelItem">
            <component :is="t.kind === '导入' ? FolderInput : t.kind === '上传' ? ArrowDownToLine : ArrowUpFromLine" />
            <div class="grow">
              <div class="clip" :title="t.name">{{ t.name }}</div>
              <small class="clip">{{ t.kind }} · {{ t.peer }}{{ t.bytes >= 0 ? ' · ' + size(t.bytes) : '' }}</small>
            </div>
            <div class="result">
              <small :class="{ warn: t.result === '失败' }">{{ t.result }}</small>
              <small :title="new Date(t.time).toLocaleString('zh-CN')">{{ new Date(t.time).toLocaleString('zh-CN',
                { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }) }}</small>
            </div>
          </div>
        </div>
      </template>
    </div>
  </template>
  <div v-if="state.quick" class="veil quickVeil" @click.self="closeQuick">
      <div class="dialog quickCard" role="dialog" aria-label="快速分享单个文件" aria-modal="true">
        <div class="between">
          <b>快速分享 · {{ remaining(state.quick.expires) }}</b>
          <button aria-label="关闭并停止快速分享" @click="closeQuick"><X /></button>
        </div>
        <img :src="state.quick.qr" alt="扫码下载此文件" />
        <div>
          <div class="clip" :title="state.quick.name">{{ state.quick.name }}</div>
          <small>{{ size(state.quick.bytes) }} · 扫码仅下载此文件</small>
        </div>
        <button class="primary" @click="emit('copy', state.quick.url)"><Copy :size="16" />复制下载链接</button>
        <small>局域网内持链接即可下载，关闭即停止分享</small>
      </div>
  </div>
</template>
