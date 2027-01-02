import { createRouter, createWebHistory } from 'vue-router'
import AuditLogView from './views/AuditLogView.vue'
import HomeView from './views/HomeView.vue'
import KnotKeyView from './views/KnotKeyView.vue'
import SinkView from './views/SinkView.vue'
import TenantView from './views/TenantView.vue'

export function createAppRouter() {
  return createRouter({
    history: createWebHistory(),
    routes: [
      { path: '/', name: 'home', component: HomeView },
      // The key in App.vue makes a new view for each tenant.
      { path: '/tenants/:id', name: 'tenant', component: TenantView, props: true },
      { path: '/tenants/:id/sinks/:sinkId', name: 'sink', component: SinkView, props: true },
      { path: '/tenants/:id/audit-log', name: 'audit-log', component: AuditLogView, props: true },
      { path: '/knot-key', name: 'knot-key', component: KnotKeyView },
      { path: '/:rest(.*)', redirect: '/' },
    ],
  })
}
