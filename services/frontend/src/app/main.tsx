import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import {
  createBrowserRouter,
  createRoutesFromElements,
  Link,
  Navigate,
  Route,
  RouterProvider,
} from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { AdminPage } from '../pages/admin'
import { AuthorPage, CategoriesPage, CommunityPage } from '../pages/community'
import { AboutPage, GreetingPage } from '../pages/info'
import { PasswordResetPage } from '../pages/password-reset'
import { SettingsPage } from '../pages/settings'
import { applyTheme } from '../shared/appearance'
import { Notifications, NotificationsConnection } from '../widgets/notifications'
import { refreshSession } from '../shared/api'
import { FeedPage, PublicationPage } from '../pages/feed'
import { feeds, Layout } from '../widgets/layout'
import { AuthRoute } from './routes/auth-route'
import './styles/index.scss'

const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
const loadEditor = () =>
  import('../pages/publication-editor').then((module) => ({
    Component: module.PublicationEditorPage,
  }))

function render() {
  const router = createBrowserRouter(
    createRoutesFromElements(
      <Route
        hydrateFallbackElement={
          <p className="missing-page" role="status">
            Загрузка страницы…
          </p>
        }
      >
        <Route path="/login" element={<AuthRoute />} />
        <Route path="/registration" element={<AuthRoute registration />} />
        <Route path="/forgot-password" element={<PasswordResetPage key="forgot" />} />
        <Route path="/reset-password" element={<PasswordResetPage key="reset" confirmation />} />
        <Route element={<Layout notifications={<Notifications />} />}>
          <Route path="/authors" element={<CommunityPage />} />
          <Route path="/authors/:id" element={<AuthorPage />} />
          <Route path="/categories" element={<CategoriesPage />} />
          <Route path="/subscriptions" element={<CommunityPage />} />
          <Route path="/greeting" element={<GreetingPage />} />
          <Route path="/settings" element={<Navigate to="/settings/profile" replace />} />
          <Route path="/settings/:section" element={<SettingsPage />} />
          <Route path="/admin" element={<AdminPage />} />
          <Route index element={<FeedPage />} />
          {Object.keys(feeds)
            .filter((path) => path !== '/')
            .map((path) => (
              <Route key={path} path={path} element={<FeedPage />} />
            ))}
        </Route>
        <Route path="/about" element={<AboutPage />} />
        <Route path="/publications/:id" element={<PublicationPage />} />
        <Route path="/publication/create" lazy={loadEditor} />
        <Route path="/publication/edit/:id" lazy={loadEditor} />
        <Route
          path="*"
          element={
            <main className="missing-page">
              <h1>Страница не найдена</h1>
              <Link to="/">Все публикации</Link>
            </main>
          }
        />
      </Route>,
    ),
  )
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <NotificationsConnection />
        <RouterProvider router={router} />
      </QueryClientProvider>
    </StrictMode>,
  )
}

applyTheme()
void refreshSession().then(render, render)
