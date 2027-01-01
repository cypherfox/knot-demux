<script setup lang="ts">
import { ref } from 'vue'

// A button that asks before it acts.
defineProps<{ label: string; question: string; confirm: string }>()
const emit = defineEmits<{ confirm: [] }>()
const asking = ref(false)

function act() {
  asking.value = false
  emit('confirm')
}
</script>

<template>
  <button v-if="!asking" type="button" class="button" @click="asking = true">{{ label }}</button>
  <span v-else role="group" class="inline-flex flex-wrap items-center gap-2 text-sm text-slate-700">
    {{ question }}
    <button type="button" class="button-danger" @click="act">{{ confirm }}</button>
    <button type="button" class="button" @click="asking = false">Cancel</button>
  </span>
</template>
