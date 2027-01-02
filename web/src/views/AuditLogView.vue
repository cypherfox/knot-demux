<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { listAuditLog, problem, type AuditEntry, type AuditLog } from '../client'
import PageName from '../components/PageName.vue'
import { moment } from '../date'

const props = defineProps<{ id: string }>()
const entries = ref<AuditEntry[]>([])
const titles = ref<AuditLog['titles']>('shown')
const more = ref(false)
const loaded = ref(false)
const loading = ref(false)
const message = ref('')

onMounted(() => load())

async function load(before?: number) {
  loading.value = true
  const result = await listAuditLog({ path: { tenant_id: props.id }, query: { before } })
  loading.value = false
  message.value = result.data ? '' : problem(result)
  if (!result.data) return
  entries.value.push(...result.data.entries)
  more.value = result.data.more
  if (result.data.titles !== 'shown' || !before) titles.value = result.data.titles
  loaded.value = true
}

function changes(e: AuditEntry) {
  const names = (e.changed ?? []).map((c) => {
    if (c === 'name') return `name (before: ${e.old_name})`
    return c === 'url' ? 'URL' : 'token'
  })
  const last = names.pop()
  return names.length ? `${names.join(', ')} and ${last}` : last
}

function what(e: AuditEntry): string {
  const pages = e.subtree ? 'a page and its subpages' : 'a page'
  switch (e.action) {
    case 'tenant_created':
      return 'created the tenant'
    case 'sink_created':
      return `added the sink ${e.object}`
    case 'sink_changed':
      return `changed the ${changes(e)} of the sink ${e.object}`
    case 'sink_deleted':
      return `deleted the sink ${e.object}`
    case 'page_followed':
      return `made ${e.object} follow ${pages}`
    case 'page_changed':
      return e.subtree
        ? `made ${e.object} follow the subpages of a page too`
        : `made ${e.object} no longer follow the subpages of a page`
    case 'page_taken_over':
      return `took over ${pages} that ${e.object} follows`
    case 'page_removed':
      return `made ${e.object} no longer follow a page`
    case 'member_invited':
      return `invited ${e.object}`
    case 'invitation_withdrawn':
      return `withdrew the invitation to ${e.object}`
    case 'invitation_declined':
      return `declined the invitation to ${e.object}`
    case 'member_joined':
      return 'joined the tenant'
    case 'member_left':
      return 'left the tenant'
    case 'member_removed':
      return `removed ${e.object}`
    case 'role_changed':
      return `made ${e.object} ${e.role === 'admin' ? 'an admin' : 'an ordinary member'}`
    case 'token_created':
      return `created the API token ${e.object}`
    case 'token_revoked':
      return `revoked the API token ${e.object}`
    case 'token_revoked_at_login':
      return `was refused at login, which revoked the API token ${e.object}`
  }
}
</script>

<template>
  <p v-if="message" role="alert" class="alert mb-8">{{ message }}</p>
  <RouterLink :to="{ name: 'tenant', params: { id } }" class="text-sm text-slate-600 underline">Back to the tenant</RouterLink>
  <h1 class="mt-2 text-2xl font-semibold text-slate-900">Audit log</h1>
  <template v-if="loaded">
    <p class="mt-3 text-sm text-slate-600">Who changed what in the last 90 days. Only admins can see this.</p>
    <p v-if="titles === 'no_key'" class="alert mt-6">
      <RouterLink to="/knot-key" class="underline">Add your Knot key</RouterLink> to see the titles of pages.
    </p>
    <p v-else-if="titles === 'key_rejected'" class="alert mt-6">
      Knot no longer accepts your key. <RouterLink to="/knot-key" class="underline">Add a new one</RouterLink> to see the
      titles of pages.
    </p>
    <p v-else-if="titles === 'unavailable'" class="alert mt-6">Knot is not responding, so the titles of pages are missing.</p>
    <p v-if="!entries.length" class="mt-6 text-slate-600">Nothing has changed in the last 90 days.</p>
    <ul v-else aria-label="Audit log" class="mt-6 divide-y divide-slate-200 border-y border-slate-200">
      <li v-for="e in entries" :key="e.id" class="break-words py-3">
        <p class="text-slate-900">
          {{ e.user }} {{ what(e) }}<template v-if="e.api_token"> with the API token {{ e.api_token }}</template>
        </p>
        <PageName v-if="e.page" :page="e.page" :titles-shown="titles === 'shown'" class="block text-sm" />
        <time :datetime="e.at" class="block text-sm text-slate-500">{{ moment(e.at) }}</time>
      </li>
    </ul>
    <button v-if="more" type="button" class="button mt-4" :disabled="loading" @click="load(entries.at(-1)?.id)">
      Show older
    </button>
  </template>
</template>
