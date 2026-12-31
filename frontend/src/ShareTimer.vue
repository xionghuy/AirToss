<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Timer, X } from 'lucide-vue-next'
import { desktop, type Config } from './api'

const props = defineProps<{ config: Config; expires?: number; running: boolean; busy: boolean }>()
const emit = defineEmits<{ saved: []; error: [unknown] }>()
const open = ref(false), enabled = ref(false), minutes = ref(30), saving = ref(false)
const now = ref(Date.now())
watch(() => props.expires, (end, _, cleanup) => {
  if (!end) return
  now.value = Date.now()
  const tick = window.setInterval(() => (now.value = Date.now()), 1000)
  cleanup(() => clearInterval(tick))
}, { immediate: true })
const label = computed(() => {
  if (!props.expires) return props.config.temporary ? `临时共享 · ${props.config.minutes} 分钟` : '临时共享'
  const remaining = Math.max(0, Math.ceil((props.expires - now.value) / 1000))
  return `剩余 ${Math.floor(remaining / 60)}:${String(remaining % 60).padStart(2, '0')}`
})
function show() {
  enabled.value = props.config.temporary
  minutes.value = props.config.minutes || 30
  open.value = true
}
async function save() {
  if (!desktop || saving.value) return
  saving.value = true
  try {
    await desktop.SetTemporary(enabled.value, enabled.value ? minutes.value : props.config.minutes || 30)
    open.value = false
    emit('saved')
  } catch (e) {
    emit('error', e)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <button class="timerButton" :class="{ timed: config.temporary }" :disabled="busy"
    aria-label="设置临时共享" title="设置临时共享" @click="show">
    <Timer :size="16" />{{ label }}
  </button>
  <Teleport to="body">
    <div v-if="open" class="veil" @click.self="open = false" @keydown.esc="open = false">
      <form class="dialog" role="dialog" aria-label="临时共享" @submit.prevent="save">
        <div class="between">
          <h2>临时共享</h2>
          <button type="button" aria-label="关闭" @click="open = false"><X /></button>
        </div>
        <label class="between">到时自动停止共享
          <input v-model="enabled" type="checkbox" role="switch" autofocus />
        </label>
        <label v-if="enabled" class="between">共享时长（分钟）
          <input v-model.number="minutes" class="field" type="number" min="1" max="1440" required />
        </label>
        <small v-if="enabled">{{ running ? '保存后从现在开始重新计时' : '每次开启共享时开始计时' }}，可设 1–1440 分钟。到期将断开连接并中止未完成的传输，已保存的文件会保留。</small>
        <small v-else>共享将持续到手动停止或彻底退出程序。</small>
        <button class="primary" :disabled="saving || busy">保存</button>
      </form>
    </div>
  </Teleport>
</template>

<style scoped>
.timerButton {
  gap: 5px;
  white-space: nowrap;
  min-height: 34px;
  font-variant-numeric: tabular-nums;
}
.timed { color: var(--blue); font-weight: 600; }
input.field { width: 105px; text-align: center; }
input[role="switch"] {
  appearance: none;
  width: 40px;
  height: 23px;
  border-radius: 14px;
  background: var(--muted);
  cursor: pointer;
  padding: 3px;
}
input[role="switch"]::before {
  content: '';
  display: block;
  width: 17px;
  height: 17px;
  border-radius: 50%;
  background: white;
  transition: transform .16s;
}
input:checked { background: var(--blue); }
input:checked::before { transform: translateX(17px); }
</style>
