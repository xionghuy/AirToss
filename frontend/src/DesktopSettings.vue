<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { Settings, X } from 'lucide-vue-next'
import { desktop, type Startup, type State } from './api'

defineProps<{ state: State; disabled: boolean }>()
const emit = defineEmits<{ tell: [value: unknown] }>()
const open = ref(false)
const startup = ref<Startup>()
const saving = ref(false)
const settings = [
  ['enabled', '开机自启动'],
  ['tray', '启动时隐藏到托盘'],
  ['share', '启动时开启共享'],
] as const

async function show() {
  open.value = true
  startup.value = undefined
  try {
    startup.value = await desktop!.Startup()
  } catch (e) {
    emit('tell', e)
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
function escape(e: KeyboardEvent) {
  if (e.key === 'Escape') open.value = false
}
onMounted(() => window.addEventListener('keydown', escape))
onUnmounted(() => window.removeEventListener('keydown', escape))
</script>

<template>
  <button title="设置" aria-label="设置" :aria-expanded="open" :disabled="disabled" @click="show"><Settings /></button>
  <template v-if="open">
    <div class="panelBackdrop" @click="open = false"></div>
    <div class="panel settingsPanel">
      <div class="between">
        <b>设置</b>
        <button aria-label="关闭面板" @click="open = false"><X :size="16" /></button>
      </div>
      <button v-for="[key, label] in settings" :key="key" class="between setting" role="switch"
        :aria-checked="!!startup?.[key]" :disabled="saving || !startup || (key !== 'enabled' && !startup.enabled)"
        @click="change(key)">{{ label }}<span /></button>
      <div class="storage">
        <b>{{ state.portable ? '便携模式' : '程序目录不可写，使用用户目录' }}</b>
        <small>设置与传输记录保存在</small>
        <small class="clip" :title="state.storage">{{ state.storage }}</small>
      </div>
    </div>
  </template>
</template>
