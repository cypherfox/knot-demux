import { client } from './api/client.gen'

// Node, which runs the tests, cannot request relative URLs.
client.setConfig({ baseUrl: window.location.origin + '/api' })

export { deleteSession, getSession, type Session } from './api'
