import { createRootRoute, createRoute, createRouter, redirect } from '@tanstack/react-router'
import { HistoryPage } from './pages/history'
import { PlanPage } from './pages/plan'
import { RunPage } from './pages/run'
import { SignInPage } from './pages/sign-in'
import { AppsPage, PlatformPage } from './pages/workloads'
import { NotFound, Root } from './ui/root'

const root = createRootRoute({
  component: Root,
  notFoundComponent: NotFound,
})

const text = (value: unknown) => (typeof value === 'string' ? value : undefined)

const routes = root.addChildren([
  createRoute({ getParentRoute: () => root, path: '/', beforeLoad: () => redirect({ to: '/apps', throw: true }) }),
  createRoute({ getParentRoute: () => root, path: '/apps', component: AppsPage }),
  createRoute({ getParentRoute: () => root, path: '/platform', component: PlatformPage }),
  createRoute({ getParentRoute: () => root, path: '/history', component: HistoryPage }),
  createRoute({ getParentRoute: () => root, path: '/runs/$id', component: RunPage }),
  createRoute({
    getParentRoute: () => root,
    path: '/plans/$id',
    component: PlanPage,
    validateSearch: (search: Record<string, unknown>) => ({ problem: text(search.problem) }),
  }),
  createRoute({
    getParentRoute: () => root,
    path: '/sign-in',
    component: SignInPage,
    validateSearch: (search: Record<string, unknown>) => ({ problem: text(search.problem), return_to: text(search.return_to) }),
  }),
])

export const router = createRouter({ routeTree: routes, scrollRestoration: true })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
