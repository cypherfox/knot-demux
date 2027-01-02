<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { createApiToken, listApiTokens, problem, revokeApiToken, type ApiToken, type CreatedApiToken } from '../client'
import ConfirmButton from './ConfirmButton.vue'

const props = defineProps<{ tenantId: string }>()
const path = { tenant_id: props.tenantId }
const address = `${window.location.origin}/api/tenants/${props.tenantId}/sinks`
const tokens = ref<ApiToken[]>([])
const name = ref('')
const message = ref('')
/** The token just created, which the server never shows again. */
const created = ref<CreatedApiToken>()

onMounted(load)

async function load() {
  const result = await listApiTokens({ path })
  if (result.data) tokens.value = result.data
  else message.value = problem(result)
}

async function create() {
  const result = await createApiToken({ path, body: { name: name.value } })
  message.value = result.data ? '' : problem(result)
  if (!result.data) return
  created.value = result.data
  name.value = ''
  await load()
}

async function revoke(token: ApiToken) {
  const result = await revokeApiToken({ path: { ...path, token_id: token.id } })
  message.value = result.response?.ok ? '' : problem(result)
  if (result.response?.ok && created.value?.id === token.id) created.value = undefined
  await load()
}
</script>

<template>
  <section class="mt-10">
    <h2 class="text-lg font-semibold text-slate-900">API tokens</h2>
    <p class="mt-3 text-sm text-slate-600">
      With an API token, a script can manage the sinks of this tenant at
      <code class="break-all">{{ address }}</code
      >. It acts for you, and stops working when you revoke it or leave the tenant.
    </p>
    <p v-if="message" role="alert" class="alert mt-3">{{ message }}</p>
    <div v-if="created" role="status" class="mt-3 rounded-md border border-slate-300 bg-slate-50 p-4 text-sm text-slate-700">
      Copy the new token now. It is not shown again.
      <code class="mt-2 block select-all break-all text-slate-900">{{ created.token }}</code>
    </div>
    <ul v-if="tokens.length" class="mt-3 divide-y divide-slate-200 border-y border-slate-200">
      <li v-for="token in tokens" :key="token.id" class="flex flex-wrap items-center gap-3 py-3">
        <div class="mr-auto min-w-0 break-words text-slate-900">
          {{ token.name }}
          <span class="block text-sm text-slate-500"
            >Created by {{ token.created_by }} on
            {{ new Date(token.created_at).toLocaleDateString('en-GB', { dateStyle: 'long' }) }}</span
          >
        </div>
        <ConfirmButton
          label="Revoke"
          question="Scripts that use it stop working at once."
          :confirm="`Revoke ${token.name}`"
          @confirm="revoke(token)"
        />
      </li>
    </ul>
    <form class="mt-4 flex flex-wrap gap-2" @submit.prevent="create">
      <input v-model="name" aria-label="Token name" placeholder="What it is for" required maxlength="100" class="field" />
      <button class="button">Create token</button>
    </form>
  </section>
</template>
