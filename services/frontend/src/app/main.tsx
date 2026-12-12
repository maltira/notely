import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import {
  createBrowserRouter,
  createRoutesFromElements,
  Link,
  Route,
  RouterProvider,
} from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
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
        <Route element={<Layout />}>
          <Route index element={<FeedPage />} />
          {Object.keys(feeds)
            .filter((path) => path !== '/')
            .map((path) => (
              <Route key={path} path={path} element={<FeedPage />} />
            ))}
        </Route>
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
        <RouterProvider router={router} />
      </QueryClientProvider>
    </StrictMode>,
  )
}

void refreshSession().then(render, render)
