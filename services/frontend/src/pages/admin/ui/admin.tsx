import { useState } from 'react'
import type { FormEvent } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { Navigate, useSearchParams } from 'react-router-dom'
import { useSession } from '../../../features/auth'
import { api, jsonRequest } from '../../../shared/api'
import type { User } from '../../../shared/api'
import { Pagination, SearchForm, ui } from '../../../shared/ui'
import type { PageMeta } from '../../../shared/ui'
import styles from './admin.module.scss'

type EditorMode = { kind: 'create' } | { kind: 'edit'; user: User }

export function AdminPage() {
  const viewer = useSession()?.user
  const [params, setParams] = useSearchParams()
  const [form, setForm] = useState<EditorMode>()
  const cache = useQueryClient()
  const query = useQuery({
    queryKey: ['admin-users', viewer?.id, params.toString()],
    queryFn: ({ signal }) =>
      api<{ users: User[]; pagination: PageMeta }>(
        '/admin/users?' +
          new URLSearchParams({
            page: params.get('page') ?? '1',
            search: params.get('search') ?? '',
            sort_by: params.get('sort_by') ?? 'created_at',
            sort_desc: params.get('sort_desc') ?? 'true',
          }),
        { signal },
        'required',
      ),
    enabled: viewer?.role === 'admin',
  })
  const change = useMutation({
    mutationFn: ({ path, method, body }: { path: string; method: string; body?: object }) =>
      api('/admin/users' + path, jsonRequest(method, body), 'required'),
    onSuccess: async () => {
      setForm(undefined)
      await Promise.all([
        cache.invalidateQueries({ queryKey: ['admin-users'] }),
        cache.invalidateQueries({ queryKey: ['people'] }),
        cache.invalidateQueries({ queryKey: ['author'] }),
      ])
    },
  })
  if (!viewer) return <Navigate to="/login" replace />
  if (viewer.role !== 'admin')
    return (
      <section className={ui.section}>
        <h1>Администрирование</h1>
        <p role="alert">Доступ есть только у администратора.</p>
      </section>
    )
  const editing = form?.kind === 'edit' ? form.user : undefined

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const values = new FormData(event.currentTarget)
    const fields = Object.fromEntries(values)
    change.mutate({
      path: editing ? '/' + encodeURIComponent(editing.id) : '',
      method: editing ? 'PUT' : 'POST',
      body: fields,
    })
  }

  function updateParam(key: string, value: string, resetPage = true) {
    setParams((current) => {
      const next = new URLSearchParams(current)
      if (resetPage) next.delete('page')
      if (value) next.set(key, value)
      else next.delete(key)
      return next
    })
  }

  return (
    <section className={ui.section}>
      <header className={ui.heading}>
        <h1>Список всех пользователей</h1>
      </header>
      <div className={ui.actions}>
        <SearchForm
          value={params.get('search') ?? ''}
          label="Поиск по имени или почте"
          onSearch={(search) => updateParam('search', search)}
        />
        <select
          aria-label="Сортировка пользователей"
          value={params.get('sort') ?? 'created_at:desc'}
          onChange={(event) => {
            const [sort, order] = event.target.value.split(':')
            setParams((current) => {
              const next = new URLSearchParams(current)
              next.delete('page')
              next.set('sort', event.target.value)
              next.set('sort_by', sort)
              next.set('sort_desc', String(order === 'desc'))
              return next
            })
          }}
        >
          <option value="created_at:desc">Сначала новые</option>
          <option value="name:asc">По имени</option>
          <option value="email:asc">По почте</option>
          <option value="last_visit:desc">По последнему визиту</option>
        </select>
        <button
          className={ui.primary}
          disabled={change.isPending}
          onClick={() => {
            change.reset()
            setForm({ kind: 'create' })
          }}
        >
          Создать пользователя
        </button>
      </div>
      {form && (
        <section className={ui.panel}>
          <h2>{editing ? 'Редактировать пользователя' : 'Создать пользователя'}</h2>
          <form key={editing?.id ?? 'new'} className={ui.form} onSubmit={submit}>
            <label>
              Имя
              <input
                name="name"
                required
                minLength={2}
                maxLength={64}
                defaultValue={editing?.name}
              />
            </label>
            <label>
              Почта
              <input name="email" required type="email" defaultValue={editing?.email} />
            </label>
            {editing ? (
              <label>
                О пользователе
                <textarea name="description" defaultValue={editing.description} maxLength={500} />
              </label>
            ) : (
              <label>
                Пароль
                <input
                  name="password"
                  type="password"
                  autoComplete="new-password"
                  required
                  minLength={8}
                  maxLength={24}
                />
              </label>
            )}
            <label>
              Роль
              <select
                name="role"
                defaultValue={editing?.role ?? 'user'}
                disabled={editing?.id === viewer.id}
              >
                <option value="user">Пользователь</option>
                <option value="admin">Администратор</option>
              </select>
            </label>
            <div className={ui.actions}>
              <button className={ui.primary} disabled={change.isPending}>
                Сохранить
              </button>
              <button
                type="button"
                disabled={change.isPending}
                onClick={() => {
                  setForm(undefined)
                  change.reset()
                }}
              >
                Отмена
              </button>
            </div>
          </form>
        </section>
      )}
      {(query.error || change.error) && (
        <p className={ui.error} role="alert">
          {(query.error ?? change.error)?.message}
        </p>
      )}
      {query.isPending && <p role="status">Загрузка пользователей…</p>}
      {query.data?.users.length === 0 && <p>Пользователи не найдены.</p>}
      {Boolean(query.data?.users.length) && (
        <div className={styles.scroll}>
          <table className={styles.table}>
            <thead>
              <tr>
                <th>Имя</th>
                <th>Почта</th>
                <th>Роль</th>
                <th>Статус</th>
                <th>Последний визит</th>
                <th>Действия</th>
              </tr>
            </thead>
            <tbody>
              {query.data?.users.map((item) => (
                <tr key={item.id}>
                  <td>{item.name}</td>
                  <td>{item.email}</td>
                  <td>{item.role === 'admin' ? 'Администратор' : 'Пользователь'}</td>
                  <td>{item.is_block ? 'Заблокирован' : 'Активен'}</td>
                  <td>
                    {item.last_visit_at && !item.last_visit_at.startsWith('0001-')
                      ? new Date(item.last_visit_at).toLocaleString('ru-RU')
                      : '—'}
                  </td>
                  <td>
                    <div className={ui.actions}>
                      <button
                        disabled={change.isPending}
                        onClick={() => {
                          change.reset()
                          setForm({ kind: 'edit', user: item })
                        }}
                      >
                        Редактировать
                      </button>
                      {item.id !== viewer.id && (
                        <>
                          <button
                            disabled={change.isPending}
                            onClick={() =>
                              change.mutate({
                                path: '/' + encodeURIComponent(item.id) + '/block',
                                method: 'PATCH',
                                body: { is_block: !item.is_block },
                              })
                            }
                          >
                            {item.is_block ? 'Разблокировать' : 'Заблокировать'}
                          </button>
                          <button
                            disabled={change.isPending}
                            onClick={() => {
                              if (window.confirm('Удалить аккаунт «' + item.name + '»?'))
                                change.mutate({
                                  path: '/' + encodeURIComponent(item.id),
                                  method: 'DELETE',
                                })
                            }}
                          >
                            Удалить
                          </button>
                        </>
                      )}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <Pagination
        page={query.data?.pagination}
        onPage={(page) => updateParam('page', String(page), false)}
      />
    </section>
  )
}
