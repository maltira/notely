import type { FormEvent } from 'react'
import { Icon } from './icon'
import styles from './workspace.module.scss'

export type PageMeta = { page: number; total: number; total_pages: number }

export function Pagination({ page, onPage }: { page?: PageMeta; onPage: (page: number) => void }) {
  if (!page || (page.total_pages < 2 && page.page < 2)) return null
  return (
    <nav className={styles.actions} aria-label="Страницы">
      <button disabled={page.page <= 1} onClick={() => onPage(page.page - 1)}>
        Назад
      </button>
      <span>Страница {page.page}</span>
      <button disabled={page.page >= page.total_pages} onClick={() => onPage(page.page + 1)}>
        Дальше
      </button>
    </nav>
  )
}

export function SearchForm({
  value,
  label,
  onSearch,
}: {
  value: string
  label: string
  onSearch: (value: string) => void
}) {
  function search(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    onSearch(String(new FormData(event.currentTarget).get('search') ?? '').trim())
  }
  return (
    <form className={styles.actions} onSubmit={search}>
      <input
        key={value}
        name="search"
        type="search"
        aria-label={label}
        placeholder={label}
        defaultValue={value}
      />
      <button type="submit">
        <Icon name="search" />
        Найти
      </button>
    </form>
  )
}

export function Avatar({ name, src }: { name: string; src?: string }) {
  return src ? (
    <img className={styles.avatar} src={src} alt="" />
  ) : (
    <span aria-hidden="true" className={styles.avatar}>
      {Array.from(name)[0]?.toUpperCase() ?? '?'}
    </span>
  )
}
