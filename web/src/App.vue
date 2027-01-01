<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { deleteSession, getSession, type Session } from './client'
import { leaveTo } from './navigate'

const loginErrors: Record<string, string> = {
  not_allowed: 'Your account is not allowed to use knot-demux. Ask its operator for access, or log in with another account.',
  login_failed: 'The login did not complete. Please try again.',
  unavailable: 'The login is unavailable right now. Please try again in a moment.',
}

const state = ref<'loading' | 'visitor' | 'user' | 'broken'>('loading')
const session = ref<Session>()
const message = ref('')
const loginLink = ref('/auth/login')
const loggingOut = ref(false)

onMounted(async () => {
  const error = new URLSearchParams(window.location.search).get('error')
  if (error !== null) {
    message.value = loginErrors[error] ?? loginErrors.login_failed!
    if (error === 'not_allowed') loginLink.value = '/auth/login?switch_account'
    window.history.replaceState(null, '', window.location.pathname)
  }
  // Without a response, the server could not be reached.
  const { data, response } = await getSession()
  if (data) {
    session.value = data
    state.value = 'user'
    return
  }
  if (response?.status === 401) {
    state.value = 'visitor'
    return
  }
  state.value = 'broken'
  message.value = 'knot-demux is not responding. Please reload the page in a moment.'
})

async function logOut() {
  loggingOut.value = true
  message.value = ''
  const { data, response } = await deleteSession({
    headers: { 'X-CSRF-Token': session.value!.csrf_token },
  })
  if (data) {
    leaveTo(data.redirect_url)
    return
  }
  if (response?.status === 401) {
    state.value = 'visitor'
    return
  }
  loggingOut.value = false
  message.value = 'Logging out failed, so you are still logged in. Please try again.'
}
</script>

<template>
  <header v-if="state === 'user' && session" class="border-b border-slate-200">
    <div class="mx-auto flex max-w-2xl items-center justify-end gap-4 px-6 py-3 text-sm">
      <span class="text-slate-700" :title="session.user.email">{{ session.user.name }}</span>
      <button
        type="button"
        class="rounded-md border border-slate-300 px-3 py-1.5 font-medium text-slate-700 hover:bg-slate-50 disabled:opacity-50"
        :disabled="loggingOut"
        @click="logOut"
      >
        Log out
      </button>
    </div>
  </header>
  <main class="mx-auto max-w-2xl px-6 py-24">
    <h1 class="text-4xl font-semibold tracking-tight text-slate-900">knot-demux</h1>
    <p class="mt-4 text-lg text-slate-600">Send Knot page events to your own receivers.</p>
    <p v-if="message" role="alert" class="mt-8 rounded-md border border-amber-300 bg-amber-50 px-4 py-3 text-amber-900">
      {{ message }}
    </p>
    <a
      v-if="state === 'visitor'"
      :href="loginLink"
      class="mt-8 inline-block rounded-md bg-slate-900 px-4 py-2 font-medium text-white hover:bg-slate-700"
      >{{ loginLink === '/auth/login' ? 'Log in' : 'Use another account' }}</a
    >
  </main>
</template>
