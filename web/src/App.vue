<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { deleteSession, getKnotKey, getSession, listTenants } from './client'
import { longDate } from './date'
import { leaveTo } from './navigate'
import { knotKey, session, tenants } from './store'

const loginErrors: Record<string, string> = {
  not_allowed: 'Your account is not allowed to use knot-demux. Ask its operator for access, or log in with another account.',
  login_failed: 'The login did not complete. Please try again.',
  unavailable: 'The login is unavailable right now. Please try again in a moment.',
}

const route = useRoute()
const router = useRouter()
const state = ref<'loading' | 'ready' | 'broken'>('loading')
const message = ref('')
const loginLink = ref('/auth/login')
const loggingOut = ref(false)
const currentTenant = computed(() => String(route.params.id ?? ''))

onMounted(async () => {
  session.value = undefined
  tenants.value = []
  knotKey.value = undefined
  const error = new URLSearchParams(window.location.search).get('error')
  if (error !== null) {
    message.value = loginErrors[error] ?? loginErrors.login_failed!
    if (error === 'not_allowed') loginLink.value = '/auth/login?switch_account'
    await router.isReady()
    await router.replace('/') // so that a reload does not repeat the message
  }
  // Without a response, the server could not be reached.
  const { data, response } = await getSession()
  if (!data && response?.status !== 401) {
    state.value = 'broken'
    message.value = 'knot-demux is not responding. Please reload the page in a moment.'
    return
  }
  if (data) {
    session.value = data
    // If these fail, only the switcher or a warning is missing. The pages
    // report problems.
    const [listed, key] = await Promise.all([listTenants(), getKnotKey()])
    tenants.value = listed.data ?? []
    knotKey.value = key.data
  }
  state.value = 'ready'
})

function switchTenant(event: Event) {
  void router.push({ name: 'tenant', params: { id: (event.target as HTMLSelectElement).value } })
}

async function logOut() {
  loggingOut.value = true
  message.value = ''
  const { data, response } = await deleteSession()
  if (data) {
    leaveTo(data.redirect_url)
    return
  }
  loggingOut.value = false
  if (response?.status !== 401) {
    message.value = 'Logging out failed, so you are still logged in. Please try again.'
  }
}
</script>

<template>
  <header v-if="session" class="border-b border-slate-200">
    <div class="mx-auto flex max-w-3xl flex-wrap items-center gap-4 px-6 py-3 text-sm">
      <RouterLink to="/" class="font-semibold text-slate-900">knot-demux</RouterLink>
      <select
        v-if="tenants.length"
        aria-label="Tenant"
        class="field"
        :value="tenants.some((t) => t.id === currentTenant) ? currentTenant : ''"
        @change="switchTenant"
      >
        <option value="" disabled>Choose a tenant</option>
        <option v-for="tenant in tenants" :key="tenant.id" :value="tenant.id">{{ tenant.name }}</option>
      </select>
      <RouterLink to="/knot-key" class="ml-auto text-slate-700 underline">Knot key</RouterLink>
      <span class="text-slate-700" :title="session.user.email">{{ session.user.name }}</span>
      <button type="button" class="button" :disabled="loggingOut" @click="logOut">Log out</button>
    </div>
  </header>
  <main v-if="session && state === 'ready'" class="mx-auto max-w-3xl px-6 py-10">
    <p v-if="message" role="alert" class="alert mb-8">{{ message }}</p>
    <p v-if="knotKey?.expiry_warning && knotKey.expires_on" class="alert mb-8">
      <template v-if="knotKey.expiry_warning === 'soon'"
        >Your Knot key expires on {{ longDate(knotKey.expires_on) }}. Then the pages that you follow bring no more
        events.</template
      >
      <template v-else
        >Your Knot key was due to expire on {{ longDate(knotKey.expires_on) }}. Without a working key, the pages that you
        follow bring no events.</template
      >
      {{ ' ' }}<RouterLink to="/knot-key" class="underline">Replace your key</RouterLink>
    </p>
    <RouterView v-slot="{ Component }">
      <component :is="Component" :key="route.path" />
    </RouterView>
  </main>
  <main v-else class="mx-auto max-w-2xl px-6 py-24">
    <h1 class="text-4xl font-semibold tracking-tight text-slate-900">knot-demux</h1>
    <p class="mt-4 text-lg text-slate-600">Send Knot page events to your own receivers.</p>
    <p v-if="message" role="alert" class="alert mt-8">{{ message }}</p>
    <a
      v-if="state === 'ready'"
      :href="loginLink"
      class="mt-8 inline-block rounded-md bg-slate-900 px-4 py-2 font-medium text-white hover:bg-slate-700"
      >{{ loginLink === '/auth/login' ? 'Log in' : 'Use another account' }}</a
    >
  </main>
</template>
