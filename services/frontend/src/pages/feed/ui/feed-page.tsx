import { useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Link,
  Navigate,
  useLocation,
  useOutletContext,
  useParams,
  useSearchParams,
} from 'react-router-dom'
import {
  CategoryTags,
  formatPublishedAt,
  getPublication,
  listPublications,
  PublicationDocument,
  PublicationPreview,
  setFavorite,
} from '../../../entities/publication'
import type { Publication } from '../../../entities/publication'
import { useSession } from '../../../features/auth'
import { Icon } from '../../../shared/ui'
import { feeds } from '../../../widgets/layout'
import type { FeedContext } from '../../../widgets/layout'
import styles from './feed.module.scss'

export function FeedPage() {
  const user = useSession()?.user
  const location = useLocation()
  const { wide } = useOutletContext<FeedContext>()
  const [params, setParams] = useSearchParams()
  const feed = feeds[location.pathname as keyof typeof feeds]
  const search = params.get('search') ?? ''
  const page = Math.max(1, Number.parseInt(params.get('page') ?? '1', 10) || 1)
  const following = location.pathname === '/' && params.get('feed') === 'following' && Boolean(user)
  const canFilter = location.pathname === '/' && !following
  const category = canFilter ? (params.get('category_id') ?? '') : ''
  const feedTop = useRef<HTMLElement>(null)

  const list = useQuery({
    queryKey: ['publications', feed.apiPath, user?.id, following, search, page, category],
    queryFn: ({ signal }) => {
      const query = new URLSearchParams({ page: String(page), limit: '20' })
      if (search) query.set('search', search)
      if (category) query.set('category_id', category)
      return listPublications(
        following ? '/publications/following' : feed.apiPath,
        following ? 'required' : feed.access,
        query,
        signal,
      )
    },
    enabled: feed.access !== 'required' || Boolean(user),
  })

  if (feed.access === 'required' && !user) return <Navigate to="/login" replace />

  function changeParam(key: string, value: string) {
    const next = new URLSearchParams(params)
    if (key !== 'page') next.delete('page')
    if (value) next.set(key, value)
    else next.delete(key)
    setParams(next)
    if (key === 'page') feedTop.current?.scrollIntoView({ block: 'start' })
  }

  const heading = search
    ? `Результаты по запросу «${search}»`
    : following
      ? 'Лента подписок'
      : feed.title
  const back = location.pathname + location.search

  return (
    <section className={styles.feed} ref={feedTop}>
      <header className={styles.heading}>
        <h1>
          {search && (
            <button
              className={styles.back}
              aria-label="Сбросить поиск"
              onClick={() => changeParam('search', '')}
            >
              <Icon name="arr-black" />
            </button>
          )}
          {heading}
        </h1>
        {search && list.data ? (
          <p>Найдено публикаций: {list.data.pagination.total}</p>
        ) : (
          !search && <p>Воспользуйтесь поиском, чтобы отыскать что-то конкретное</p>
        )}
      </header>
      {user && location.pathname === '/' && (
        <div className={styles.tabs} aria-label="Лента">
          <button aria-pressed={!following} onClick={() => changeParam('feed', '')}>
            Все публикации
          </button>
          <button aria-pressed={following} onClick={() => changeParam('feed', 'following')}>
            Лента подписок
          </button>
        </div>
      )}
      {list.isPending && (
        <div
          className={styles.cards}
          data-wide={wide}
          aria-busy="true"
          aria-label="Загрузка публикаций"
        >
          {Array.from({ length: 6 }, (_, index) => (
            <div className={styles.skeleton} key={index} />
          ))}
        </div>
      )}
      {list.isError && (
        <div className={styles.status}>
          <p role="alert">{list.error.message}</p>
          <button onClick={() => void list.refetch()}>Повторить</button>
        </div>
      )}
      {list.data && (
        <>
          {list.data.publications.length === 0 && (
            <p className={styles.status}>Ничего не найдено</p>
          )}
          <div className={styles.cards} data-wide={wide}>
            {list.data.publications.map((publication) => (
              <PublicationPreview
                key={publication.id}
                title={publication.title}
                text={publication.plain_text}
                categories={publication.categories.map((item) => item.name)}
                author={publication.author?.name ?? 'Автор недоступен'}
                publishedAt={publication.created_at}
                back={back}
                href={
                  (publication.is_draft ? '/publication/edit/' : '/publications/') + publication.id
                }
                actions={
                  <div className={styles.cardActions}>
                    {!publication.is_draft && (
                      <span aria-label={'В избранном: ' + publication.favorites_count}>
                        <Icon name="saved-outline" />
                        {publication.favorites_count}
                      </span>
                    )}
                    {user?.id === publication.user_id && (
                      <Link
                        to={'/publication/edit/' + publication.id}
                        aria-label={'Редактировать «' + (publication.title || 'Черновик') + '»'}
                      >
                        <Icon name="edit-2" />
                      </Link>
                    )}
                  </div>
                }
              />
            ))}
          </div>
          {(page > 1 || list.data.pagination.total_pages > page) && (
            <nav className={styles.pagination} aria-label="Страницы ленты">
              <button disabled={page <= 1} onClick={() => changeParam('page', String(page - 1))}>
                Назад
              </button>
              <span>Страница {page}</span>
              <button
                disabled={page >= list.data.pagination.total_pages}
                onClick={() => changeParam('page', String(page + 1))}
              >
                Дальше
              </button>
            </nav>
          )}
        </>
      )}
    </section>
  )
}

export function PublicationPage() {
  const { id = '' } = useParams()
  const location = useLocation()
  const user = useSession()?.user
  const back = location.state?.back ?? '/'
  const queryClient = useQueryClient()
  const [share, setShare] = useState<'copied' | 'show'>()
  const queryKey = ['publication', id, user?.id]
  const publication = useQuery({ queryKey, queryFn: ({ signal }) => getPublication(id, signal) })
  const favorite = useMutation({
    mutationFn: (selected: boolean) => setFavorite(id, selected),
    onSuccess: (update) => {
      queryClient.setQueryData<Publication>(
        queryKey,
        (previous) => previous && { ...previous, ...update },
      )
      void queryClient.invalidateQueries({ queryKey: ['publications'] })
    },
  })

  async function sharePublication() {
    try {
      await navigator.clipboard.writeText(window.location.href)
      setShare('copied')
    } catch {
      setShare('show')
    }
  }

  return (
    <main className={styles.viewer}>
      <article className={styles.paper}>
        <Link to={back} className={styles.close} aria-label="Закрыть публикацию">
          <Icon name="close" />
        </Link>
        {publication.isPending && <p role="status">Загрузка публикации…</p>}
        {publication.isError && <p role="alert">{publication.error.message}</p>}
        {publication.data && (
          <>
            <header>
              <CategoryTags
                names={publication.data.categories.map((item) => item.name)}
                emptyLabel="Категории не указаны"
              />
              <h1>{publication.data.title || 'Черновик'}</h1>
              <time dateTime={publication.data.created_at}>
                {formatPublishedAt(publication.data.created_at)}
              </time>
            </header>
            <div className={styles.document}>
              <PublicationDocument
                content={publication.data.content}
                plainText={publication.data.plain_text}
              />
            </div>
            <footer>
              {publication.data.author?.name ? (
                <Link className={styles.author} to={'/authors/' + publication.data.user_id}>
                  {publication.data.author.name}
                </Link>
              ) : (
                <span className={styles.author}>Автор недоступен</span>
              )}
              <div className={styles.detailActions}>
                {!publication.data.is_draft && (
                  <button type="button" onClick={() => void sharePublication()}>
                    Поделиться
                  </button>
                )}
                {user?.id === publication.data.user_id && (
                  <Link to={'/publication/edit/' + id}>Редактировать</Link>
                )}
                {user && !publication.data.is_draft && (
                  <button
                    type="button"
                    aria-pressed={publication.data.is_favorite}
                    aria-label={
                      publication.data.is_favorite
                        ? 'Убрать из избранного'
                        : 'Сохранить в избранное'
                    }
                    disabled={favorite.isPending}
                    onClick={() => favorite.mutate(!publication.data.is_favorite)}
                  >
                    <Icon name={publication.data.is_favorite ? 'saved-fill' : 'saved-outline'} />
                  </button>
                )}
              </div>
            </footer>
            {share === 'copied' && <p role="status">Ссылка скопирована</p>}
            {share === 'show' && (
              <input
                readOnly
                aria-label="Ссылка на публикацию"
                value={window.location.href}
                onFocus={(event) => event.currentTarget.select()}
              />
            )}
            {favorite.error && <p role="alert">{favorite.error.message}</p>}
          </>
        )}
      </article>
    </main>
  )
}
