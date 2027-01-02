<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { checkAccess, problem, type AccessReport, type MemberAccess } from '../client'
import PageName from './PageName.vue'

const props = defineProps<{ tenantId: string }>()
const report = ref<AccessReport>()
const message = ref('')

onMounted(async () => {
  const result = await checkAccess({ path: { tenant_id: props.tenantId } })
  if (result.data) report.value = result.data
  else message.value = problem(result)
})

const gaps = computed(() => report.value?.members.filter((m) => m.state !== 'checked' || m.hidden_pages.length) ?? [])

function unchecked(m: MemberAccess) {
  switch (m.state) {
    case 'no_key':
      return 'no Knot key'
    case 'key_rejected':
      return 'Knot no longer accepts their key'
    default:
      return 'Knot is not responding'
  }
}
</script>

<template>
  <p v-if="message" role="alert" class="alert mt-10">The access of members to followed pages is unknown. {{ message }}</p>
  <section v-if="report?.members.length" class="mt-10">
    <h2 class="text-lg font-semibold text-slate-900">Access to followed pages</h2>
    <p v-if="!gaps.length" class="mt-3 text-sm text-slate-600">All members can see all followed pages.</p>
    <template v-else>
      <p class="mt-3 text-sm text-slate-600">
        Some members may not see all pages that the sinks of this tenant follow. You can change that in Knot. Events are
        still forwarded as long as the member who added a page can see it.
      </p>
      <ul aria-label="Members without full access" class="mt-3 divide-y divide-slate-200 border-y border-slate-200">
        <li v-for="m in gaps" :key="m.user_id" class="break-words py-3">
          <template v-if="m.state === 'checked'">
            <span class="text-amber-800"
              >{{ m.name }} can't see {{ m.hidden_pages.length }} followed
              {{ m.hidden_pages.length === 1 ? 'page' : 'pages' }}</span
            >
            <ul class="mt-1 list-disc pl-5 text-sm">
              <li v-for="page in m.hidden_pages" :key="page.page_id">
                <PageName :page="page" :titles-shown="report.titles === 'shown'" />
              </li>
            </ul>
          </template>
          <span v-else class="text-slate-700">{{ m.name }} can't be checked: {{ unchecked(m) }}.</span>
        </li>
      </ul>
    </template>
  </section>
</template>
