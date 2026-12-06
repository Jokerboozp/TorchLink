import { createRouter, createWebHistory } from 'vue-router'
import { createRoutes } from './routes.ts'
import { pageViews } from './views.ts'

export { createRoutes, linkablePages, PAGES } from './routes.ts'
export const router = createRouter({
  history: createWebHistory(),
  routes: createRoutes(page => pageViews[page])
})
