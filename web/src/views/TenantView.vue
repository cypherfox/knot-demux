<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  changeMember,
  createInvitation,
  deleteTenant,
  getTenant,
  listMembers,
  listTenantInvitations,
  listTenants,
  problem,
  removeMember,
  withdrawInvitation,
  type Member,
  type Role,
  type Tenant,
  type TenantInvitation,
} from '../client'
import AccessSection from '../components/AccessSection.vue'
import ConfirmButton from '../components/ConfirmButton.vue'
import SinkSection from '../components/SinkSection.vue'
import TokenSection from '../components/TokenSection.vue'
import { session, tenants } from '../store'

const props = defineProps<{ id: string }>()
const router = useRouter()
const message = ref('')
const notice = ref('')
const missing = ref(false)
const tenant = ref<Tenant>()
const members = ref<Member[]>([])
const invitations = ref<TenantInvitation[]>([])
const email = ref('')
const isAdmin = computed(() => tenant.value?.role === 'admin')
const path = { tenant_id: props.id }

onMounted(load)

async function load() {
  const found = await getTenant({ path })
  missing.value = found.response?.status === 404
  if (!found.data) {
    tenant.value = undefined
    if (!missing.value) message.value = problem(found)
    return
  }
  const admin = found.data.role === 'admin'
  const [people, open] = await Promise.all([listMembers({ path }), admin ? listTenantInvitations({ path }) : undefined])
  if (!people.data) message.value = problem(people)
  else if (open && !open.data) message.value = problem(open)
  else {
    members.value = people.data
    invitations.value = open?.data ?? []
    tenant.value = found.data
  }
}

/** Reports the outcome of a change and shows the state after it, even if it failed. */
async function after(result: { error?: unknown; response?: Response }) {
  notice.value = ''
  message.value = result.response?.ok ? '' : problem(result)
  await load()
}

async function leavePage() {
  tenants.value = (await listTenants()).data ?? tenants.value.filter((t) => t.id !== props.id)
  await router.push('/')
}

async function setRole(member: Member, event: Event) {
  const select = event.target as HTMLSelectElement
  const role = select.value as Role
  select.value = member.role // shows the new role only once it is saved
  await after(await changeMember({ path: { ...path, user_id: member.user_id }, body: { role } }))
}

async function remove(member: Member) {
  const result = await removeMember({ path: { ...path, user_id: member.user_id } })
  if (result.response?.ok && member.user_id === session.value?.user.id) await leavePage()
  else await after(result)
}

async function invite() {
  const result = await createInvitation({ path, body: { email: email.value } })
  await after(result)
  if (result.data) {
    email.value = ''
    notice.value = `${result.data.email} can now accept the invitation after logging in. knot-demux sends no email, so please tell them.`
  }
}

async function withdraw(invitation: TenantInvitation) {
  await after(await withdrawInvitation({ path: { ...path, invitation_id: invitation.id } }))
}

async function destroy() {
  const result = await deleteTenant({ path })
  if (result.response?.ok) await leavePage()
  else await after(result)
}

const me = computed(() => members.value.find((m) => m.user_id === session.value?.user.id))
</script>

<template>
  <p v-if="message" role="alert" class="alert mb-8">{{ message }}</p>
  <p v-if="missing" class="text-slate-600">
    There is no such tenant, or you no longer belong to it.
    <RouterLink to="/" class="underline">Show your tenants</RouterLink>
  </p>
  <template v-if="tenant">
    <h1 class="break-words text-2xl font-semibold text-slate-900">{{ tenant.name }}</h1>

    <SinkSection :tenant-id="tenant.id" />

    <section class="mt-10">
      <h2 class="text-lg font-semibold text-slate-900">Members</h2>
      <ul class="mt-3 divide-y divide-slate-200 border-y border-slate-200">
        <li v-for="member in members" :key="member.user_id" class="flex flex-wrap items-center gap-3 py-3">
          <div class="mr-auto min-w-0 break-words">
            <span class="font-medium text-slate-900">{{ member.name }}</span>
            <span v-if="member === me" class="text-slate-500"> (you)</span>
            <span class="block text-sm text-slate-500">{{ member.email }}</span>
          </div>
          <template v-if="isAdmin">
            <select :aria-label="`Role of ${member.name}`" class="field" :value="member.role" @change="setRole(member, $event)">
              <option value="admin">admin</option>
              <option value="member">member</option>
            </select>
            <ConfirmButton
              v-if="member !== me"
              label="Remove"
              question="They lose access at once."
              :confirm="`Remove ${member.name}`"
              @confirm="remove(member)"
            />
          </template>
          <span v-else class="text-sm text-slate-500">{{ member.role }}</span>
        </li>
      </ul>
    </section>

    <AccessSection v-if="isAdmin" :tenant-id="tenant.id" />

    <section v-if="isAdmin" class="mt-10">
      <h2 class="text-lg font-semibold text-slate-900">Invitations</h2>
      <p v-if="notice" role="status" class="mt-3 text-sm text-slate-700">{{ notice }}</p>
      <ul v-if="invitations.length" class="mt-3 divide-y divide-slate-200 border-y border-slate-200">
        <li v-for="invitation in invitations" :key="invitation.id" class="flex flex-wrap items-center gap-3 py-3">
          <div class="mr-auto min-w-0 break-words text-slate-900">
            {{ invitation.email }}
            <span class="block text-sm text-slate-500"
              >Expires on
              {{ new Date(invitation.expires_at).toLocaleDateString('en-GB', { dateStyle: 'long' }) }}</span
            >
          </div>
          <button type="button" class="button" @click="withdraw(invitation)">Withdraw</button>
        </li>
      </ul>
      <form class="mt-4 flex flex-wrap gap-2" @submit.prevent="invite">
        <input v-model="email" type="email" aria-label="Email address" placeholder="name@example.com" required class="field" />
        <button class="button-primary">Invite</button>
      </form>
    </section>

    <TokenSection :tenant-id="tenant.id" />

    <section v-if="isAdmin" class="mt-10">
      <h2 class="text-lg font-semibold text-slate-900">Audit log</h2>
      <RouterLink :to="{ name: 'audit-log', params: { id: tenant.id } }" class="mt-3 inline-block text-sm underline"
        >Show who changed what</RouterLink
      >
    </section>

    <section class="mt-10 flex flex-wrap gap-3 border-t border-slate-200 pt-6">
      <ConfirmButton
        v-if="me"
        label="Leave tenant"
        question="You lose access until an admin invites you again."
        :confirm="`Leave ${tenant.name}`"
        @confirm="remove(me)"
      />
      <ConfirmButton
        v-if="isAdmin"
        label="Delete tenant"
        question="This deletes the tenant and everything in it for all members. It cannot be undone."
        :confirm="`Delete ${tenant.name}`"
        @confirm="destroy"
      />
    </section>
  </template>
</template>
