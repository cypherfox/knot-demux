<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  acceptInvitation,
  createTenant,
  declineInvitation,
  listMyInvitations,
  listTenants,
  problem,
  type MyInvitation,
  type Tenant,
} from '../client'
import { session, tenants } from '../store'

const router = useRouter()
const loaded = ref(false)
const message = ref('')
const invitations = ref<MyInvitation[]>([])
const name = ref('')

onMounted(load)

async function load() {
  const [mine, invited] = await Promise.all([listTenants(), listMyInvitations()])
  if (!mine.data) message.value = problem(mine)
  else if (!invited.data) message.value = problem(invited)
  else {
    tenants.value = mine.data
    invitations.value = invited.data
    loaded.value = true
  }
}

async function enter(tenant: Tenant) {
  tenants.value = (await listTenants()).data ?? [...tenants.value, tenant]
  await router.push({ name: 'tenant', params: { id: tenant.id } })
}

async function create() {
  const result = await createTenant({ body: { name: name.value } })
  if (result.data) await enter(result.data)
  else message.value = problem(result)
}

async function accept(invitation: MyInvitation) {
  const result = await acceptInvitation({ path: { invitation_id: invitation.id } })
  if (result.data) await enter(result.data)
  else {
    await load()
    message.value = problem(result)
  }
}

async function decline(invitation: MyInvitation) {
  const result = await declineInvitation({ path: { invitation_id: invitation.id } })
  await load()
  message.value = result.response?.ok ? '' : problem(result)
}
</script>

<template>
  <p v-if="message" role="alert" class="alert mb-8">{{ message }}</p>
  <template v-if="loaded">
    <section v-if="invitations.length" class="mb-10 space-y-3">
      <div
        v-for="invitation in invitations"
        :key="invitation.id"
        class="flex flex-wrap items-center gap-3 rounded-md border border-slate-200 px-4 py-3"
      >
        <p class="mr-auto text-slate-900">
          You are invited to <strong>{{ invitation.tenant_name }}</strong>
          <span class="block text-sm text-slate-500"
            >Expires on {{ new Date(invitation.expires_at).toLocaleDateString('en-GB', { dateStyle: 'long' }) }}</span
          >
        </p>
        <button type="button" class="button-primary" @click="accept(invitation)">Accept</button>
        <button type="button" class="button" @click="decline(invitation)">Decline</button>
      </div>
    </section>

    <h1 class="text-2xl font-semibold text-slate-900">Your tenants</h1>
    <ul v-if="tenants.length" class="mt-4 divide-y divide-slate-200 border-y border-slate-200">
      <li v-for="tenant in tenants" :key="tenant.id">
        <RouterLink
          :to="{ name: 'tenant', params: { id: tenant.id } }"
          class="flex justify-between gap-4 py-3 text-slate-900 hover:bg-slate-50"
        >
          <span class="min-w-0 break-words font-medium">{{ tenant.name }}</span>
          <span class="text-sm text-slate-500">{{ tenant.role }}</span>
        </RouterLink>
      </li>
    </ul>
    <p v-else class="mt-4 text-slate-600">
      You don't belong to a tenant yet. Create one, or ask an admin of an existing tenant to invite you.
    </p>
    <form class="mt-6 flex flex-wrap gap-2" @submit.prevent="create">
      <input v-model="name" aria-label="Tenant name" placeholder="Tenant name" required maxlength="100" class="field" />
      <button class="button-primary">Create tenant</button>
    </form>

    <p v-if="!session?.user.email_verified" class="mt-10 text-sm text-slate-600">
      You can't receive invitations, because your identity provider has not verified your email address. Verify it
      there, then log in again.
    </p>
  </template>
</template>
