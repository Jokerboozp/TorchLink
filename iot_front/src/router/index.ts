import { createRouter, createWebHistory } from 'vue-router'
import { createRoutes } from './routes.ts'
import { pageViews } from './views.ts'

export { linkablePages } from './routes.ts'
export const router = createRouter({
  history: createWebHistory(),
  routes: createRoutes(page => pageViews[page])
})
