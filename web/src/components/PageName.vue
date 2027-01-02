<script setup lang="ts">
import type { PageRef } from '../client'

/** titlesShown is false if all titles are missing, which says nothing about this page. */
defineProps<{ page: PageRef; titlesShown: boolean }>()
</script>

<template>
  <span v-if="page.title !== undefined" class="font-medium text-slate-900"
    ><span v-if="page.icon" aria-hidden="true" class="mr-1.5">{{ page.icon }}</span>{{ page.title || 'Untitled' }}</span
  >
  <span v-else>
    <span v-if="titlesShown" class="text-slate-700">A page you can't see in Knot</span>
    <span class="block break-all font-mono text-sm text-slate-700">{{ page.page_id }}</span>
  </span>
</template>
