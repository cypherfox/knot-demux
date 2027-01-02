<script setup lang="ts">
import { onMounted, ref } from 'vue'
import {
  changeSubscriptions,
  getSink,
  listPages,
  listSubscriptions,
  problem,
  type Page,
  type Sink,
  type Subscription,
  type SubscriptionChanges,
  type Subscriptions,
} from '../client'
import PagePicker from '../components/PagePicker.vue'

const props = defineProps<{ id: string; sinkId: string }>()
const path = { tenant_id: props.id, sink_id: props.sinkId }
const sink = ref<Sink>()
const followed = ref<Subscriptions>()
const pages = ref<Page[]>()
const missing = ref(false)
const message = ref('')
const saving = ref(false)

onMounted(async () => {
  const [found, subscriptions, visible] = await Promise.all([getSink({ path }), listSubscriptions({ path }), listPages()])
  missing.value = found.response?.status === 404
  if (missing.value) return
  if (!found.data) message.value = problem(found)
  else if (!subscriptions.data) message.value = problem(subscriptions)
  else {
    sink.value = found.data
    followed.value = subscriptions.data
    pages.value = visible.data
    // Otherwise the page explains already why there are no titles.
    if (!visible.data && subscriptions.data.titles === 'shown') message.value = problem(visible)
  }
})

async function change(body: SubscriptionChanges) {
  saving.value = true
  const result = await changeSubscriptions({ path, body })
  saving.value = false
  if (result.data) followed.value = result.data
  message.value = result.data ? '' : problem(result)
}

function choose(page: Page, choice: 'none' | 'page' | 'subtree') {
  return change(
    choice === 'none' ? { remove: [page.id] } : { set: [{ page_id: page.id, subtree: choice === 'subtree' }] },
  )
}

function pauseReason(s: Subscription) {
  switch (s.paused) {
    case 'left_tenant':
      return `${s.added_by} left the tenant`
    case 'no_key':
      return `${s.added_by} has no Knot key`
    case 'key_rejected':
      return `Knot no longer accepts ${s.added_by}'s key`
    case 'knot_unavailable':
      return 'Knot is not responding'
    case 'page_archived':
      return "The page is in Knot's archive"
    default:
      return `${s.added_by} can't see the page in Knot any more, or it was deleted`
  }
}

// Then events depend on the user's own key. Without a title, they can't see the page.
const canTakeOver = (s: Subscription) => s.paused && s.paused !== 'knot_unavailable' && s.title !== undefined
</script>

<template>
  <p v-if="message" role="alert" class="alert mb-8">{{ message }}</p>
  <p v-if="missing" class="text-slate-600">
    There is no such sink, or you no longer belong to its tenant.
    <RouterLink to="/" class="underline">Show your tenants</RouterLink>
  </p>
  <template v-if="sink && followed">
    <RouterLink :to="{ name: 'tenant', params: { id } }" class="text-sm text-slate-600 underline">Back to the tenant</RouterLink>
    <h1 class="mt-2 break-words text-2xl font-semibold text-slate-900">{{ sink.name }}</h1>
    <p class="break-all text-sm text-slate-500">{{ sink.url }}</p>

    <p v-if="followed.titles === 'no_key'" class="alert mt-6">
      <RouterLink to="/knot-key" class="underline">Add your Knot key</RouterLink> to see titles and choose pages.
    </p>
    <p v-else-if="followed.titles === 'key_rejected'" class="alert mt-6">
      Knot no longer accepts your key.
      <RouterLink to="/knot-key" class="underline">Add a new one</RouterLink> to see titles and choose pages.
    </p>
    <p v-else-if="followed.titles === 'unavailable'" class="alert mt-6">
      Knot is not responding, so titles are missing and you can't choose pages. Please reload the page in a moment.
    </p>

    <section class="mt-8">
      <h2 class="text-lg font-semibold text-slate-900">Followed pages</h2>
      <p v-if="!followed.subscriptions.length" class="mt-3 text-slate-600">This sink doesn't follow any pages yet.</p>
      <ul v-else aria-label="Followed pages" class="mt-3 divide-y divide-slate-200 border-y border-slate-200">
        <li v-for="s in followed.subscriptions" :key="s.page_id" class="flex flex-wrap items-center gap-3 py-3">
          <div class="mr-auto min-w-0 break-words">
            <span v-if="s.title !== undefined" class="font-medium text-slate-900"
              ><span v-if="s.icon" aria-hidden="true" class="mr-1.5">{{ s.icon }}</span>{{ s.title || 'Untitled' }}</span
            >
            <template v-else>
              <span v-if="followed.titles === 'shown'" class="text-slate-700">A page you can't see in Knot</span>
              <span class="block break-all font-mono text-sm text-slate-700">{{ s.page_id }}</span>
            </template>
            <span class="block text-sm text-slate-500"
              >{{ s.subtree ? 'Page and subpages' : 'This page' }} · Added by {{ s.added_by }}</span
            >
            <span v-if="s.paused" class="block text-sm text-amber-800">Paused: {{ pauseReason(s) }}.</span>
          </div>
          <button
            v-if="canTakeOver(s)"
            type="button"
            class="button"
            :aria-label="`Take over ${s.title || s.page_id}`"
            title="Use your own Knot key for this page"
            :disabled="saving"
            @click="change({ set: [{ page_id: s.page_id, subtree: s.subtree }] })"
          >
            Take over
          </button>
          <button
            type="button"
            class="button"
            :aria-label="`Remove ${s.title || s.page_id}`"
            :disabled="saving"
            @click="change({ remove: [s.page_id] })"
          >
            Remove
          </button>
        </li>
      </ul>
    </section>

    <section v-if="pages" class="mt-10">
      <h2 class="mb-3 text-lg font-semibold text-slate-900">Choose pages</h2>
      <PagePicker :pages="pages" :subscriptions="followed.subscriptions" :disabled="saving" @choose="choose" />
    </section>
  </template>
</template>
