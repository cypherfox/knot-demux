import { ref } from 'vue'
import type { KnotKey, Session, Tenant } from './api'

/** The logged-in user, or undefined. */
export const session = ref<Session>()
/** What is known about the user's Knot key. */
export const knotKey = ref<KnotKey>()
/** The user's tenants, for the switcher and the start page. */
export const tenants = ref<Tenant[]>([])
