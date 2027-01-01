<script setup lang="ts">
import type { SinkStatus } from '../client'
import { moment } from '../date'

defineProps<{ status: SinkStatus }>()

const states = {
  connecting: { text: 'Connecting', dot: 'bg-slate-400' },
  connected: { text: 'Connected', dot: 'bg-green-600' },
  partly: { text: 'Partly connected', dot: 'bg-amber-500' },
  disconnected: { text: 'Not connected', dot: 'bg-red-600' },
}
</script>

<template>
  <span class="block text-sm text-slate-500">
    <span class="mr-1.5 inline-block size-2 rounded-full" :class="states[status.state].dot" aria-hidden="true" />
    <span class="text-slate-700">{{ states[status.state].text }}</span>
    ·
    <template v-if="status.last_delivery_at">Last delivery: {{ moment(status.last_delivery_at) }}</template>
    <template v-else>Nothing delivered yet</template>
  </span>
  <span v-if="status.last_error && status.last_error_at" class="block text-sm text-slate-500"
    >Last problem: {{ status.last_error }} ({{ moment(status.last_error_at) }})</span
  >
</template>
