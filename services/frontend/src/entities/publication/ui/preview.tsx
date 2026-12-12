import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { formatPublishedAt } from '../lib/format-published-at'
import styles from './preview.module.scss'

export function CategoryTags({ names, emptyLabel }: { names: string[]; emptyLabel: string }) {
  return (
    <div className={styles.tags}>
      {names.length > 0 ? (
        names.map((name) => <span key={name}>{name}</span>)
      ) : (
        <span>{emptyLabel}</span>
      )}
    </div>
  )
}

export function PublicationPreview({
  title,
  text,
  categories,
  author,
  publishedAt,
  href,
  back,
  actions,
}: {
  title: string
  text: string
  categories: string[]
  author: string
  publishedAt?: string
  href?: string
  back?: string
  actions?: ReactNode
}) {
  const body = (
    <>
      <CategoryTags names={categories} emptyLabel="Публикация 📗" />
      <div className={styles.excerpt}>
        <div>
          <h2>{title || 'Здесь будет название публикации'}</h2>
          {publishedAt ? (
            <time dateTime={publishedAt}>{formatPublishedAt(publishedAt)}</time>
          ) : (
            <span>Сегодня</span>
          )}
        </div>
        <p>{text || (href ? '' : 'Здесь будет содержимое публикации')}</p>
      </div>
    </>
  )

  return (
    <article className={styles.card}>
      {href ? (
        <Link className={styles.cardBody} to={href} state={{ back }}>
          {body}
        </Link>
      ) : (
        <div className={styles.cardBody}>{body}</div>
      )}
      <footer>
        <span>{author}</span>
        {actions}
      </footer>
    </article>
  )
}
