<script setup lang="ts">
import { ref } from 'vue'
import { changeSink, createSink, problem, type Sink } from '../client'

// Adds a sink, or changes the given one.
const props = defineProps<{ tenantId: string; sink?: Sink }>()
const emit = defineEmits<{ done: [] }>()

const name = ref(props.sink?.name ?? '')
const url = ref(props.sink?.url ?? '')
const token = ref('')
const removeToken = ref(false)
const message = ref('')
const saving = ref(false)

async function save() {
  saving.value = true
  const path = { tenant_id: props.tenantId }
  // Without a token property, the stored token stays as it is.
  const body = {
    name: name.value,
    url: url.value,
    ...(removeToken.value ? { token: '' } : token.value ? { token: token.value } : {}),
  }
  const result = props.sink
    ? await changeSink({ path: { ...path, sink_id: props.sink.id }, body })
    : await createSink({ path, body: { ...body, type: 'knot-websocket' } })
  saving.value = false
  if (result.data) emit('done')
  else message.value = problem(result)
}
</script>

<template>
  <form class="w-full space-y-3 rounded-md border border-slate-200 bg-slate-50 p-4" @submit.prevent="save">
    <p v-if="message" role="alert" class="alert">{{ message }}</p>
    <label class="block text-sm font-medium text-slate-700">
      Name
      <input v-model="name" aria-label="Name" required maxlength="100" class="field mt-1 block w-full font-normal" />
    </label>
    <label class="block text-sm font-medium text-slate-700">
      URL
      <input
        v-model="url"
        aria-label="URL"
        required
        maxlength="2048"
        placeholder="wss://receiver.example.com/events"
        autocapitalize="off"
        spellcheck="false"
        class="field mt-1 block w-full font-normal"
      />
    </label>
    <label class="block text-sm font-medium text-slate-700">
      Token (optional)
      <input
        v-model="token"
        aria-label="Token"
        type="password"
        autocomplete="new-password"
        maxlength="4096"
        :disabled="removeToken"
        class="field mt-1 block w-full font-normal disabled:opacity-50"
      />
    </label>
    <p class="text-sm text-slate-600">
      demux sends the token as a bearer token when it connects, as Knot does.
      <template v-if="sink?.has_token">
        Leave the token empty to keep the stored one. If you change the URL, enter it again.
      </template>
    </p>
    <label v-if="sink?.has_token" class="flex items-center gap-2 text-sm text-slate-700">
      <input v-model="removeToken" type="checkbox" /> Remove the stored token
    </label>
    <div class="flex gap-2">
      <button class="button-primary" :disabled="saving">{{ sink ? 'Save' : 'Create sink' }}</button>
      <button type="button" class="button" @click="emit('done')">Cancel</button>
    </div>
  </form>
</template>
