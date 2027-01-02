<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { deleteKnotKey, getKnotKey, problem, setKnotKey } from '../client'
import ConfirmButton from '../components/ConfirmButton.vue'
import { longDate } from '../date'
import { knotKey as stored } from '../store'

const message = ref('')
const notice = ref('')
const key = ref('')
const expiresOn = ref('')
const neverExpires = ref(false)
const saving = ref(false)

onMounted(async () => {
  const result = await getKnotKey()
  if (result.data) stored.value = result.data
  else message.value = problem(result)
})

async function save() {
  saving.value = true
  notice.value = ''
  const result = await setKnotKey({
    body: { key: key.value, ...(neverExpires.value ? { never_expires: true } : { expires_on: expiresOn.value }) },
  })
  saving.value = false
  message.value = result.data ? '' : problem(result)
  if (!result.data) return
  stored.value = result.data
  notice.value = 'Knot accepts the key, and it is stored.'
  key.value = expiresOn.value = ''
  neverExpires.value = false
}

async function remove() {
  notice.value = ''
  const result = await deleteKnotKey()
  message.value = result.response?.ok ? '' : problem(result)
  if (result.response?.ok) stored.value = { stored: false }
}
</script>

<template>
  <h1 class="text-2xl font-semibold text-slate-900">Your Knot key</h1>
  <p class="mt-4 text-slate-600">
    With an API key of your Knot account, demux shows you the pages that you can see in Knot, so that you can choose
    which ones a sink follows. The key is used in all your tenants. Nobody can read it here, not even you.
  </p>
  <p v-if="message" role="alert" class="alert mt-6">{{ message }}</p>
  <p v-if="notice" role="status" class="mt-6 text-sm text-slate-700">{{ notice }}</p>
  <template v-if="stored">
    <div v-if="stored.stored" class="mt-6 flex flex-wrap items-center gap-3 border-y border-slate-200 py-3">
      <p class="mr-auto text-slate-900">
        A key is stored.
        <template v-if="stored.expires_on">It expires on {{ longDate(stored.expires_on) }}.</template>
        <template v-else>It never expires.</template>
      </p>
      <ConfirmButton
        label="Delete key"
        question="You can't choose pages until you add another one."
        confirm="Delete my Knot key"
        @confirm="remove"
      />
    </div>

    <h2 class="mt-10 text-lg font-semibold text-slate-900">{{ stored.stored ? 'Replace the key' : 'Add a key' }}</h2>
    <p class="mt-3 text-slate-600">
      Create a key in Knot under <strong>Settings → API keys</strong>. Tick only the <strong>read</strong> scope, as
      demux never changes anything in Knot.
    </p>
    <form class="mt-4 space-y-3 rounded-md border border-slate-200 bg-slate-50 p-4" @submit.prevent="save">
      <label class="block text-sm font-medium text-slate-700">
        Key
        <input
          v-model="key"
          aria-label="Key"
          type="password"
          autocomplete="off"
          required
          maxlength="512"
          placeholder="knot_…"
          class="field mt-1 block w-full font-normal"
        />
      </label>
      <label class="block text-sm font-medium text-slate-700">
        Expires on
        <input
          v-model="expiresOn"
          aria-label="Expires on"
          type="date"
          :required="!neverExpires"
          :disabled="neverExpires"
          class="field mt-1 block font-normal disabled:opacity-50"
        />
      </label>
      <label class="flex items-center gap-2 text-sm text-slate-700">
        <input v-model="neverExpires" type="checkbox" /> The key never expires
      </label>
      <p class="text-sm text-slate-600">Copy the date from Knot, which doesn't tell demux when a key expires.</p>
      <button class="button-primary" :disabled="saving">{{ stored.stored ? 'Replace key' : 'Save key' }}</button>
    </form>
  </template>
</template>
