<script setup lang="ts" generic="T extends string">
import { computed, nextTick, ref, watch, type Component } from 'vue'
import { Check, ChevronDown } from 'lucide-vue-next'

const props = defineProps<{
  label: string
  menuId: string
  options: readonly { id: T; name: string; icon: Component; hint?: string; caption?: string }[]
  disabled?: boolean
  placeholder?: string
}>()
const target = defineModel<T>({ required: true })
const menu = ref<HTMLElement>()
const open = ref(false)
const active = ref<string>('')
const selected = computed(() => props.options.find((item) => item.id === target.value) ?? props.options[0])
const index = computed(() => props.options.findIndex((item) => item.id === active.value))

watch(
  () => [props.options, props.disabled],
  () => {
    if (props.disabled) open.value = false
    if (index.value < 0) active.value = selected.value.id
  },
)

function highlight(id: string) {
  active.value = id
  nextTick(() => menu.value?.children[index.value]?.scrollIntoView({ block: 'nearest' }))
}
function toggle() {
  open.value = !open.value
  if (open.value) highlight(selected.value.id)
}
function choose(id: T) {
  target.value = id
  open.value = false
}
function navigate(e: KeyboardEvent) {
  if (!['ArrowDown', 'ArrowUp', 'Home', 'End', 'Escape', 'Enter', ' '].includes(e.key)) return
  e.preventDefault()
  if (e.key === 'Escape') {
    open.value = false
    return
  }
  if (!open.value) return toggle()
  if (e.key === 'Enter' || e.key === ' ') return choose(props.options[index.value].id)
  const last = props.options.length - 1
  const next = e.key === 'Home' ? 0 : e.key === 'End' ? last : index.value + (e.key === 'ArrowDown' ? 1 : -1)
  highlight(props.options[Math.max(0, Math.min(last, next))].id)
}
</script>

<template>
  <div class="picker">
    <button
      type="button"
      role="combobox"
      :aria-label="label"
      :aria-controls="menuId"
      :aria-expanded="open"
      :aria-activedescendant="open ? `${menuId}-${index}` : undefined"
      :disabled="disabled"
      @click="toggle"
      @blur="open = false"
      @keydown="navigate"
    >
      <component :is="selected.icon" :size="16" />
      <span class="clip">{{ placeholder || selected.caption || selected.name }}</span>
      <ChevronDown v-if="!disabled" class="arrow" :size="14" />
    </button>
    <div v-show="open" :id="menuId" ref="menu" role="listbox" :aria-label="label" @mousedown.prevent>
      <div
        v-for="(item, i) in options"
        :id="`${menuId}-${i}`"
        :key="item.id"
        role="option"
        :aria-selected="target === item.id"
        :class="{ active: active === item.id }"
        @mousemove="active = item.id"
        @click="choose(item.id)"
      >
        <component :is="item.icon" :size="17" />
        <span class="clip"
          >{{ item.name }}<small v-if="item.hint">{{ item.hint }}</small></span
        >
        <Check v-if="target === item.id" :size="16" />
      </div>
    </div>
  </div>
</template>

<style scoped>
.picker {
  position: relative;
  font-size: 14px;
}
.picker button {
  display: flex;
  max-width: 100%;
  height: 34px;
  padding: 0 11px;
  border-radius: 10px;
  color: #255fce;
  background: #f1f6ff;
  font-weight: 500;
}
.picker button:disabled {
  opacity: 1;
  color: var(--muted);
  background: #f6f8fc;
}
.picker button:not(:disabled):hover,
.picker button[aria-expanded='true'] {
  background: #e7f0ff;
  color: var(--blue);
}
:is(.shareDuration, .accessMode) button {
  display: grid;
  grid-template-columns: 14px minmax(0, 1fr) 12px;
  gap: 0;
  width: 100%;
  height: 36px;
  padding: 0 4px;
  border: 1px solid white;
  background: #fffffff2;
  color: #295ba7;
  box-shadow: 0 3px 12px #4677b410;
}
:is(.shareDuration, .accessMode) button svg {
  width: 100%;
}
:is(.shareDuration, .accessMode) button:not(:disabled):hover,
:is(.shareDuration, .accessMode) button[aria-expanded='true'] {
  background: white;
  border-color: #98bfff;
}
.pinMode button {
  width: 100%;
  gap: 4px;
  padding: 0 5px;
  font-size: 13px;
  color: #295ba7;
  background: #f7faff;
  border-top: 1px solid #e3edfc;
  border-radius: 0 0 16px 16px;
}
:is(.pinMode, .accessMode) [role='option'] {
  height: 51px;
}
:is(.pinMode, .accessMode) small {
  font-size: 12px;
}
.accessMode [role='listbox'] {
  left: 0;
  right: auto;
  width: 184px;
}
.shareDuration {
  font-variant-numeric: tabular-nums;
}
.shareDuration [role='listbox'] {
  left: 0;
  right: auto;
  width: 158px;
}
.networkPicker button {
  height: 24px;
  padding: 0 7px;
  font-size: 13px;
  background: transparent;
}
.networkPicker [role='listbox'] {
  left: 0;
  right: auto;
  width: 256px;
}
.arrow {
  transition: transform 0.16s;
}
[aria-expanded='true'] .arrow {
  transform: rotate(180deg);
}
[role='listbox'] {
  position: absolute;
  z-index: 2;
  top: calc(100% + 7px);
  right: 0;
  width: 204px;
  max-height: min(270px, 36vh);
  overflow: auto;
  scrollbar-width: thin;
  padding: 6px;
  border: 1px solid var(--border);
  border-radius: 15px;
  background: white;
  box-shadow:
    0 12px 32px #1b49751c,
    0 2px 6px #1b497508;
}
[role='option'] {
  display: flex;
  align-items: center;
  gap: 10px;
  height: 39px;
  padding: 0 11px;
  border-radius: 9px;
  cursor: pointer;
  color: #425775;
}
[role='option'] span {
  flex: 1;
}
[role='option']:first-child {
  margin-bottom: 4px;
}
[role='option'].active {
  background: #f3f7fe;
}
[role='option'][aria-selected='true'] {
  color: var(--blue);
  background: var(--pale);
  font-weight: 600;
}
</style>
