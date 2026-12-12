import { useState } from 'react'
import type { FormEvent, ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link, NavLink, Outlet, useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import { getCategories } from '../../../entities/publication'
import { logout, useSession } from '../../../features/auth'
import { updateAppearance, useAppearance } from '../../../shared/appearance'
import { Icon } from '../../../shared/ui'
import { feeds } from '../model/feeds'
import type { FeedContext, FeedPath } from '../model/feeds'
import styles from './layout.module.scss'

export function Layout({ notifications }: { notifications: ReactNode }) {
  const session = useSession()
  const location = useLocation()
  const navigate = useNavigate()
  const [params, setParams] = useSearchParams()
  const { wide, greetingHidden } = useAppearance()
  const [error, setError] = useState('')
  const feed = feeds[location.pathname as FeedPath]
  const user = session?.user
  const primary = [
    ...(user && !greetingHidden
      ? [{ path: '/greeting', title: 'Добро пожаловать', icon: 'mood' }]
      : []),
    { path: '/', title: 'Все публикации', icon: 'home' },
    { path: '/categories', title: 'Категории', icon: 'category' },
    { path: '/authors', title: 'Авторы', icon: 'user' },
  ]
  const secondary = [
    ...(Object.keys(feeds) as FeedPath[])
      .filter((path) => path !== '/')
      .map((path) => ({ path, ...feeds[path] })),
    { path: '/subscriptions', title: 'Мои подписки', icon: 'user-check' },
  ]
  const bottom = [
    ...(user ? [{ path: '/settings', title: 'Настройки', icon: 'settings' }] : []),
    ...(user?.role === 'admin'
      ? [{ path: '/admin', title: 'Администрирование', icon: 'protect' }]
      : []),
    { path: '/about', title: 'О нас', icon: 'question-line' },
  ]
  const active = [...primary, ...secondary, ...bottom].find(
    ({ path }) =>
      path === location.pathname || (path !== '/' && location.pathname.startsWith(path + '/')),
  )
  const search = params.get('search') ?? ''
  const canFilter = location.pathname === '/' && (!user || params.get('feed') !== 'following')
  const categories = useQuery({
    queryKey: ['categories'],
    queryFn: ({ signal }) => getCategories(signal),
    enabled: canFilter,
  })

  function submitSearch(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const value = String(new FormData(event.currentTarget).get('search') ?? '').trim()
    const next = new URLSearchParams(params)
    if (value) next.set('search', value)
    else next.delete('search')
    next.delete('page')
    setParams(next)
  }

  function changeLayout(next: boolean) {
    updateAppearance({ wide: next })
  }

  function selectCategory(id: string) {
    const next = new URLSearchParams(params)
    if (id) next.set('category_id', id)
    else next.delete('category_id')
    next.delete('page')
    setParams(next)
  }

  async function signOut() {
    setError('')
    try {
      await logout()
      navigate('/login')
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Не удалось выйти из аккаунта')
    }
  }

  return (
    <div className={styles.layout}>
      <header className={styles.header}>
        <div className={styles.profile}>
          {user?.avatar_url ? (
            <img className={styles.avatar} src={user.avatar_url} alt="" />
          ) : (
            <span className={styles.avatar}>{(user?.name || 'Читатель')[0].toUpperCase()}</span>
          )}
          <div className={styles.identity}>
            <div>
              <p>{user?.name || 'Читатель'}</p>
              <p>{user?.email || 'Почта не указана'}</p>
            </div>
            {user ? (
              <button className={styles.iconButton} aria-label="Выйти" onClick={signOut}>
                <Icon name="exit" />
              </button>
            ) : (
              <Link className={styles.iconButton} to="/login" aria-label="Войти">
                <Icon name="exit" />
              </Link>
            )}
          </div>
        </div>
        <div className={styles.toolbar}>
          <div className={styles.top}>
            <div className={styles.breadcrumb}>
              <span>{feed && feed.access === 'required' ? 'Личное' : 'Главная'} /</span>
              <Icon name={active?.icon ?? 'home'} />
              {active?.title ?? feed?.title ?? 'Публикация'}
            </div>
            <div className={styles.controls}>
              {notifications}
              <Link className={styles.wordmark} to="/">
                Notely
              </Link>
            </div>
          </div>
          {feed && (
            <div className={styles.actions}>
              <form
                className={styles.search}
                onSubmit={submitSearch}
                key={location.pathname + search}
              >
                <button type="submit" aria-label="Найти публикации">
                  <Icon name="search" />
                </button>
                <input
                  name="search"
                  aria-label="Поиск по публикациям"
                  placeholder="Поиск по публикациям"
                  defaultValue={search}
                />
              </form>
              <div className={styles.controls}>
                {user && (
                  <Link className={styles.create} to="/publication/create">
                    <Icon name="add" />
                    Создать запись
                  </Link>
                )}
                {canFilter && Boolean(categories.data?.length) && (
                  <details className={styles.filters}>
                    <summary>
                      <Icon name="filter" />
                      Фильтры
                    </summary>
                    <div>
                      <select
                        aria-label="Категория"
                        value={params.get('category_id') ?? ''}
                        onChange={(event) => selectCategory(event.target.value)}
                      >
                        <option value="">Все категории</option>
                        {categories.data?.map((category) => (
                          <option key={category.id} value={category.id}>
                            {category.name}
                          </option>
                        ))}
                      </select>
                    </div>
                  </details>
                )}
                <div className={styles.views} aria-label="Вид ленты">
                  <button
                    aria-label="Плитка"
                    aria-pressed={!wide}
                    onClick={() => changeLayout(false)}
                  >
                    <Icon name="four-block" />
                  </button>
                  <button
                    aria-label="Список"
                    aria-pressed={wide}
                    onClick={() => changeLayout(true)}
                  >
                    <Icon name="columns" />
                  </button>
                </div>
              </div>
            </div>
          )}
        </div>
      </header>
      <aside className={styles.sidebar}>
        <nav aria-label="Разделы Notely">
          <p>ГЛАВНАЯ</p>
          {primary.map(({ path, icon, title }) => (
            <NavLink to={path} end={path === '/'} key={path}>
              <Icon name={icon} />
              {title}
            </NavLink>
          ))}
          <p>ЛИЧНОЕ</p>
          {secondary.map(({ path, icon, title }) => (
            <NavLink to={path} key={path}>
              <Icon name={icon} />
              {title}
            </NavLink>
          ))}
        </nav>
        <nav className={styles.secondary} aria-label="Настройки и информация">
          {bottom.map(({ path, icon, title }) => (
            <NavLink to={path} key={path}>
              <Icon name={icon} />
              {title}
            </NavLink>
          ))}
        </nav>
      </aside>
      <main className={styles.page}>
        {error && <p role="alert">{error}</p>}
        <Outlet context={{ wide } satisfies FeedContext} />
      </main>
    </div>
  )
}
