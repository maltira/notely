import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { Link, Navigate, useLocation, useParams, useSearchParams } from 'react-router-dom'
import { getCategories, listPublications, PublicationPreview } from '../../../entities/publication'
import { useSession } from '../../../features/auth'
import { Avatar, Pagination, SearchForm, ui } from '../../../shared/ui'
import { changeSubscription, getAuthor, listPeople } from '../api/community'
import type { Author } from '../api/community'

function useDirectoryParams() {
  const [params, setParams] = useSearchParams()
  return {
    search: params.get('search') ?? '',
    page: Math.max(1, Number.parseInt(params.get('page') ?? '', 10) || 1),
    onPage: (page: number) =>
      setParams((current) => {
        const next = new URLSearchParams(current)
        next.set('page', String(page))
        return next
      }),
    onSearch: (search: string) => setParams(search ? { search } : {}),
  }
}

function SubscriptionButton({ author }: { author: Author }) {
  const user = useSession()?.user
  const client = useQueryClient()
  const subscription = useMutation({
    mutationFn: () => changeSubscription(author.id, author.is_subscribed),
    onSuccess: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ['people'] }),
        client.invalidateQueries({ queryKey: ['author', author.id] }),
        client.invalidateQueries({ queryKey: ['publications'] }),
      ])
    },
  })
  if (!user || author.id === user.id) return null
  return (
    <div className={ui.actions}>
      <button
        type="button"
        aria-pressed={author.is_subscribed}
        disabled={subscription.isPending}
        onClick={() => subscription.mutate()}
      >
        {author.is_subscribed ? 'Отписаться' : 'Подписаться'}
      </button>
      {subscription.error && (
        <p className={ui.error} role="alert">
          {subscription.error.message}
        </p>
      )}
    </div>
  )
}

export function CommunityPage() {
  const user = useSession()?.user
  const { pathname } = useLocation()
  const [params] = useSearchParams()
  const view =
    pathname === '/authors'
      ? 'authors'
      : params.get('view') === 'subscribers'
        ? 'subscribers'
        : 'subscriptions'
  const nav = useDirectoryParams()
  const query = useQuery({
    queryKey: ['people', view, user?.id, nav.page, nav.search],
    queryFn: ({ signal }) => listPeople(view, nav.page, nav.search, signal),
    enabled: view === 'authors' || Boolean(user),
  })
  if (view !== 'authors' && !user) return <Navigate to="/login" replace />
  return (
    <section className={ui.section}>
      <header className={ui.heading}>
        <h1>{view === 'authors' ? 'Авторы публикаций' : 'Мои подписки'}</h1>
      </header>
      {view === 'authors' ? (
        <SearchForm value={nav.search} label="Найти автора" onSearch={nav.onSearch} />
      ) : (
        <nav className={ui.actions} aria-label="Подписки">
          <Link
            className={ui.button}
            aria-current={view === 'subscriptions' ? 'page' : undefined}
            to="/subscriptions"
          >
            Подписки
          </Link>
          <Link
            className={ui.button}
            aria-current={view === 'subscribers' ? 'page' : undefined}
            to="/subscriptions?view=subscribers"
          >
            Подписчики
          </Link>
        </nav>
      )}
      {query.isPending && <p role="status">Загрузка…</p>}
      {query.error && (
        <p role="alert" className={ui.error}>
          {query.error.message}
        </p>
      )}
      {query.data?.people.length === 0 && (
        <p>{view === 'authors' ? 'Авторы не найдены.' : 'Список пока пуст.'}</p>
      )}
      <div className={ui.rows}>
        {query.data?.people.map((author) => (
          <article className={ui.row} key={author.id}>
            <Link className={ui.actions} to={'/authors/' + author.id}>
              <Avatar name={author.name} src={author.avatar_url} />
              <span>{author.name || 'Профиль недоступен'}</span>
            </Link>
            <SubscriptionButton author={author} />
          </article>
        ))}
      </div>
      <Pagination page={query.data?.pagination} onPage={nav.onPage} />
    </section>
  )
}

export function AuthorPage() {
  const { id = '' } = useParams()
  const viewer = useSession()?.user.id
  const nav = useDirectoryParams()
  const author = useQuery({
    queryKey: ['author', id, viewer],
    queryFn: ({ signal }) => getAuthor(id, signal),
  })
  const posts = useQuery({
    queryKey: ['publications', 'author', id, nav.page],
    queryFn: ({ signal }) =>
      listPublications(
        '/authors/' + encodeURIComponent(id) + '/publications',
        'public',
        new URLSearchParams({ page: String(nav.page) }),
        signal,
      ),
    enabled: author.isSuccess,
  })
  if (author.isPending) return <p role="status">Загрузка профиля…</p>
  if (author.error)
    return (
      <p className={ui.error} role="alert">
        {author.error.message}
      </p>
    )
  return (
    <section className={ui.section}>
      <Link to="/authors">Все авторы</Link>
      <header className={ui.heading}>
        <div className={ui.actions}>
          <Avatar name={author.data.name} src={author.data.avatar_url} />
          <h1>{author.data.name}</h1>
        </div>
        {author.data.description && <p>{author.data.description}</p>}
        <div className={ui.actions}>
          <span>{author.data.followers_count ?? 0} подписчиков</span>
          <span>{author.data.following_count ?? 0} подписок</span>
        </div>
        <SubscriptionButton author={author.data} />
      </header>
      <h2>Публикации</h2>
      {posts.isPending && <p role="status">Загрузка публикаций…</p>}
      {posts.error && (
        <p className={ui.error} role="alert">
          {posts.error.message}
        </p>
      )}
      {posts.data?.publications.length === 0 && <p>Публикаций пока нет.</p>}
      <div className={ui.rows}>
        {posts.data?.publications.map((post) => (
          <PublicationPreview
            key={post.id}
            title={post.title}
            text={post.plain_text}
            categories={post.categories.map(({ name }) => name)}
            author={author.data.name}
            publishedAt={post.created_at}
            href={'/publications/' + post.id}
            back={'/authors/' + id + (nav.page > 1 ? '?page=' + nav.page : '')}
          />
        ))}
      </div>
      <Pagination page={posts.data?.pagination} onPage={nav.onPage} />
    </section>
  )
}

export function CategoriesPage() {
  const nav = useDirectoryParams()
  const query = useQuery({
    queryKey: ['categories'],
    queryFn: ({ signal }) => getCategories(signal),
  })
  const term = nav.search.toLocaleLowerCase('ru-RU')
  const groups = new Map<string, NonNullable<typeof query.data>>()
  for (const category of query.data ?? []) {
    if (!category.name.toLocaleLowerCase('ru-RU').includes(term)) continue
    const letter = Array.from(category.name)[0]?.toLocaleUpperCase('ru-RU') ?? ''
    const group = groups.get(letter) ?? []
    group.push(category)
    groups.set(letter, group)
  }
  return (
    <section className={ui.section}>
      <header className={ui.heading}>
        <h1>Категории</h1>
      </header>
      <SearchForm value={nav.search} label="Найти категорию" onSearch={nav.onSearch} />
      {query.isPending && <p role="status">Загрузка категорий…</p>}
      {query.error && (
        <p className={ui.error} role="alert">
          {query.error.message}
        </p>
      )}
      {query.isSuccess && !groups.size && <p>Категории не найдены.</p>}
      {[...groups].map(([letter, categories]) => (
        <section className={ui.panel} key={letter}>
          <h2>{letter}</h2>
          <div className={ui.actions}>
            {categories.map((category) => (
              <Link
                className={ui.button}
                key={category.id}
                to={'/?category_id=' + encodeURIComponent(category.id)}
              >
                {category.name}
              </Link>
            ))}
          </div>
        </section>
      ))}
    </section>
  )
}
