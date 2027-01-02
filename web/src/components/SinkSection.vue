<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { deleteSink, listSinks, problem, type Sink } from '../client'
import ConfirmButton from './ConfirmButton.vue'
import SinkForm from './SinkForm.vue'
import SinkStatus from './SinkStatus.vue'

const props = defineProps<{ tenantId: string }>()
const path = { tenant_id: props.tenantId }
const sinks = ref<Sink[]>()
const message = ref('')
/** The ID of the sink being edited, 'new' for the form that adds one, or ''. */
const editing = ref('')

// Keeps the status up to date. Failures are not worth a message here.
let timer: ReturnType<typeof setInterval> | undefined
onMounted(async () => {
  timer = setInterval(async () => {
    const { data } = await listSinks({ path })
    if (data) sinks.value = data
  }, 5000)
  await load()
})
onUnmounted(() => clearInterval(timer))

async function load() {
  const result = await listSinks({ path })
  if (result.data) sinks.value = result.data
  else message.value = problem(result)
}

async function close() {
  editing.value = ''
  await load()
}

async function remove(sink: Sink) {
  const result = await deleteSink({ path: { ...path, sink_id: sink.id } })
  message.value = result.response?.ok ? '' : problem(result)
  await load()
}
</script>

<template>
  <section class="mt-8">
    <h2 class="text-lg font-semibold text-slate-900">Sinks</h2>
    <p v-if="message" role="alert" class="alert mt-3">{{ message }}</p>
    <template v-if="sinks">
      <p v-if="!sinks.length" class="mt-3 text-slate-600">
        A sink is a receiver of Knot page events: a URL that demux connects to, as Knot itself would.
      </p>
      <ul v-else class="mt-3 divide-y divide-slate-200 border-y border-slate-200">
        <li v-for="sink in sinks" :key="sink.id" class="flex flex-wrap items-center gap-3 py-3">
          <SinkForm v-if="editing === sink.id" :tenant-id="tenantId" :sink="sink" @done="close" />
          <template v-else>
            <div class="min-w-0 flex-1 basis-60 break-words">
              <span class="font-medium text-slate-900">{{ sink.name }}</span>
              <span class="block break-all text-sm text-slate-500"
                >{{ sink.url }}<template v-if="sink.has_token"> (token stored)</template></span
              >
              <SinkStatus :status="sink.status" />
              <span v-if="sink.paused_pages" class="block text-sm text-amber-800"
                >{{ sink.paused_pages === 1 ? '1 followed page is' : `${sink.paused_pages} followed pages are` }} paused</span
              >
            </div>
            <RouterLink :to="{ name: 'sink', params: { id: tenantId, sinkId: sink.id } }" class="button">Pages</RouterLink>
            <button type="button" class="button" @click="editing = sink.id">Edit</button>
            <ConfirmButton
              label="Delete"
              question="Its receiver gets no more events from this sink."
              :confirm="`Delete ${sink.name}`"
              @confirm="remove(sink)"
            />
          </template>
        </li>
      </ul>
      <div class="mt-4">
        <SinkForm v-if="editing === 'new'" :tenant-id="tenantId" @done="close" />
        <button v-else type="button" class="button-primary" @click="editing = 'new'">Add sink</button>
      </div>
    </template>
  </section>
</template>
