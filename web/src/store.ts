import { ref } from 'vue'
import type { Session, Tenant } from './api'

/** The logged-in user, or undefined. */
export const session = ref<Session>()
/** The user's tenants, for the switcher and the start page. */
export const tenants = ref<Tenant[]>([])
