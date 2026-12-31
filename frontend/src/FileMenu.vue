<script setup lang="ts">
import { nextTick, ref } from 'vue'
import { Copy, FolderSearch, Pencil, Trash2, ExternalLink } from 'lucide-vue-next'
import { desktop, type FileTarget } from './api'

const emit = defineEmits<{ tell: [message: unknown]; copy: [path: string]; changed: [] }>()
const target = ref<FileTarget>()
const point = ref({ x: 0, y: 0 })
const confirm = ref<'rename' | 'delete'>()
const field = ref<HTMLInputElement>()
const menu = ref<HTMLElement>()
const next = ref(''), busy = ref(false)
let request = 0
function close() {
  if (busy.value) return
  request++
  target.value = confirm.value = undefined
}
async function show(event: MouseEvent, dir: string, name: string) {
  event.preventDefault()
  const id = ++request
  point.value = { x: event.clientX, y: event.clientY }
  try {
    const file = await desktop!.FileTarget(dir, name)
    if (request !== id) return
    target.value = file
    next.value = name
    await nextTick()
    menu.value?.querySelector('button')?.focus()
  } catch (e) { emit('tell', e) }
}
async function ask(action: 'rename' | 'delete') {
  confirm.value = action
  await nextTick()
  field.value?.focus()
  field.value?.setSelectionRange(0, next.value.lastIndexOf('.') > 0 ? next.value.lastIndexOf('.') : next.value.length)
}
async function run(action: 'open' | 'locate' | 'path' | 'rename' | 'delete') {
  if (!target.value || busy.value) return
  busy.value = true
  try {
    const value = await desktop!.FileAction(target.value, action, next.value)
    if (action === 'path') emit('copy', value)
    if (action === 'rename' || action === 'delete') emit('changed')
    target.value = confirm.value = undefined
  } catch (e) { emit('tell', e) }
  finally { busy.value = false }
}
defineExpose({ show, close })
</script>

<template>
  <div v-if="target" :class="confirm ? 'veil' : 'fileBackdrop'" @pointerdown.self="close" @contextmenu.prevent.self="close">
    <form v-if="confirm" class="dialog fileConfirm" role="dialog" aria-modal="true" @submit.prevent="run(confirm)">
      <b>{{ confirm === 'rename' ? '重命名文件' : '确认删除文件？' }}</b>
      <input v-if="confirm === 'rename'" ref="field" v-model="next" class="field" aria-label="新文件名" required maxlength="255" />
      <p v-else>{{ target.name }}</p>
      <div class="row">
        <button type="button" class="outline grow" :disabled="busy" @click="close">取消</button>
        <button class="primary grow" :class="{ danger: confirm === 'delete' }" :disabled="busy || !next.trim()">
          {{ confirm === 'rename' ? '保存' : '删除' }}
        </button>
      </div>
    </form>
    <div v-else ref="menu" class="qrMenu fileMenu" role="menu" :style="{ '--x': `${point.x}px`, '--y': `${point.y}px` }" @contextmenu.prevent>
      <button role="menuitem" @click="run('open')"><ExternalLink :size="16" />打开</button>
      <button role="menuitem" @click="run('locate')"><FolderSearch :size="16" />定位文件</button>
      <button role="menuitem" @click="run('path')"><Copy :size="16" />复制路径</button>
      <button role="menuitem" @click="ask('rename')"><Pencil :size="16" />重命名</button>
      <button role="menuitem" class="remove" @click="ask('delete')"><Trash2 :size="16" />删除</button>
    </div>
  </div>
</template>

<style scoped>
.fileBackdrop { position: fixed; inset: 0; z-index: 4; }
.fileMenu { --menu-height: 190px; }
.fileMenu button { height: 36px; justify-content: flex-start; padding: 0 13px; gap: 12px; }
.remove { color: #e75246; }
.fileConfirm p { overflow-wrap: anywhere; }
.fileConfirm button { height: 42px; }
.fileConfirm .danger { background: #d94137; color: white; }
</style>
