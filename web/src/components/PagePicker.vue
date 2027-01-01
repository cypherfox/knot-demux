<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Page, Subscription } from '../client'

// Chooses among the pages of Knot what a sink follows.
type Choice = 'none' | 'page' | 'subtree'
const props = defineProps<{ pages: Page[]; subscriptions: Subscription[]; disabled: boolean }>()
const emit = defineEmits<{ choose: [page: Page, choice: Choice] }>()

interface Row {
  page: Page
  title: string
  ancestors: Row[]
  hasChildren: boolean
  choice: Choice
}
const maxMatches = 100
const search = ref('')
const unfolded = ref(new Set<string>())

/** All pages, each one followed by those below it. */
const rows = computed(() => {
  const choices = new Map(props.subscriptions.map((s) => [s.page_id, s.subtree ? 'subtree' : 'page'] as const))
  const known = new Set(props.pages.map((p) => p.id))
  const below = new Map<string, Page[]>()
  const tops: Page[] = []
  for (const page of props.pages) {
    if (!page.parent_id || !known.has(page.parent_id)) tops.push(page)
    else if (below.has(page.parent_id)) below.get(page.parent_id)!.push(page)
    else below.set(page.parent_id, [page])
  }
  const out: Row[] = []
  const add = (page: Page, ancestors: Row[]) => {
    const children = below.get(page.id) ?? []
    const row: Row = {
      page,
      title: page.title || 'Untitled',
      ancestors,
      hasChildren: children.length > 0,
      choice: choices.get(page.id) ?? 'none',
    }
    out.push(row)
    for (const child of children) add(child, [...ancestors, row])
  }
  for (const page of tops) add(page, [])
  return out
})

const matches = computed(() => {
  const text = search.value.trim().toLowerCase()
  return text ? rows.value.filter((r) => r.title.toLowerCase().includes(text)) : undefined
})
const groups = computed(() => {
  if (matches.value) return [{ name: '', rows: matches.value.slice(0, maxMatches) }]
  const shown = rows.value.filter((r) => r.ancestors.every((a) => unfolded.value.has(a.page.id)))
  const isShared = (r: Row) => (r.ancestors[0] ?? r).page.parent_hidden
  return [
    { name: '', rows: shown.filter((r) => !isShared(r)) },
    { name: 'Shared with you', rows: shown.filter(isShared) },
  ].filter((g) => g.rows.length)
})

function toggle(row: Row) {
  if (!unfolded.value.delete(row.page.id)) unfolded.value.add(row.page.id)
}

function choose(row: Row, event: Event) {
  const select = event.target as HTMLSelectElement
  const choice = select.value as Choice
  select.value = row.choice // shows the new choice only once it is saved
  emit('choose', row.page, choice)
}

const coveredBy = (row: Row) => row.ancestors.find((a) => a.choice === 'subtree')?.title
</script>

<template>
  <input v-model="search" type="search" aria-label="Find a page" placeholder="Find a page" class="field w-full" />
  <p v-if="!pages.length" class="mt-3 text-slate-600">You can't see any pages in Knot.</p>
  <p v-else-if="matches && !matches.length" class="mt-3 text-slate-600">No page matches.</p>
  <template v-for="group in groups" :key="group.name">
    <h3 v-if="group.name" class="mt-6 text-sm font-semibold text-slate-700">{{ group.name }}</h3>
    <ul class="mt-3 divide-y divide-slate-100 border-y border-slate-200">
      <li
        v-for="row in group.rows"
        :key="row.page.id"
        class="flex items-center gap-2 py-1.5"
        :style="{ paddingLeft: matches ? undefined : `${Math.min(row.ancestors.length, 8) * 1.25}rem` }"
      >
        <template v-if="!matches">
          <button
            v-if="row.hasChildren"
            type="button"
            class="w-6 shrink-0 text-slate-500 hover:text-slate-900"
            :aria-expanded="unfolded.has(row.page.id)"
            :aria-label="`${unfolded.has(row.page.id) ? 'Hide' : 'Show'} pages below ${row.title}`"
            @click="toggle(row)"
          >
            {{ unfolded.has(row.page.id) ? '▾' : '▸' }}
          </button>
          <span v-else class="w-6 shrink-0" />
        </template>
        <div class="mr-auto min-w-0 break-words text-slate-900">
          <span v-if="row.page.icon" aria-hidden="true" class="mr-1.5">{{ row.page.icon }}</span>{{ row.title }}
          <span v-if="matches && row.ancestors.length" class="block text-sm text-slate-500">{{
            row.ancestors.map((a) => a.title).join(' / ')
          }}</span>
          <span v-if="coveredBy(row)" class="block text-sm text-slate-500">Included through {{ coveredBy(row) }}</span>
        </div>
        <select
          :aria-label="`Follow ${row.title}`"
          class="field shrink-0"
          :value="row.choice"
          :disabled="disabled"
          @change="choose(row, $event)"
        >
          <option value="none">Not followed</option>
          <option value="page">This page</option>
          <option value="subtree">Page and subpages</option>
        </select>
      </li>
    </ul>
  </template>
  <p v-if="matches && matches.length > maxMatches" class="mt-3 text-sm text-slate-600">
    These are the first {{ maxMatches }} of {{ matches.length }} matches. Enter more of the title to find others.
  </p>
</template>
