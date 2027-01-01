import { client } from './api/client.gen'
import { session } from './store'

// Node, which runs the tests, cannot request relative URLs.
client.setConfig({ baseUrl: window.location.origin + '/api' })

client.interceptors.request.use((request) => {
  if (session.value && request.method !== 'GET') request.headers.set('X-CSRF-Token', session.value.csrf_token)
  return request
})

// Without a session, App.vue shows the login.
client.interceptors.response.use((response) => {
  if (response.status === 401) session.value = undefined
  return response
})

/** Explains a failed request to the user. Without a response, the server could not be reached. */
export function problem({ error, response }: { error?: unknown; response?: Response }): string {
  const reason = (error as { error?: unknown } | undefined)?.error
  // 502 means that Knot did not answer demux. Other server errors have no helpful reason.
  if (response && (response.status < 500 || response.status === 502) && typeof reason === 'string') {
    return reason.charAt(0).toUpperCase() + reason.slice(1) + '.'
  }
  return 'knot-demux is not responding. Please try again in a moment.'
}

export * from './api'
