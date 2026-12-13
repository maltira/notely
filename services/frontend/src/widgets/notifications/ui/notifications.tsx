import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { useSession } from '../../../features/auth'
import { api, jsonRequest } from '../../../shared/api'
import { Icon, Pagination, ui } from '../../../shared/ui'
import type { PageMeta } from '../../../shared/ui'
import { useNotificationSocket } from '../model/notifications'
import type { Notification, NotificationPreferences } from '../model/notifications'
import styles from './notifications.module.scss'

const messages = {
  new_subscriber: 'подписался на вас',
  new_publication: 'опубликовал новую запись',
  publication_favorited: 'сохранил вашу публикацию',
}

function Inbox({ userID }: { userID: string }) {
  const [open, setOpen] = useState(false)
  const [page, setPage] = useState(1)
  const cache = useQueryClient()
  const count = useQuery({
    queryKey: ['notification-count', userID],
    queryFn: ({ signal }) =>
      api<{ unread_count: number }>('/notifications/unread-count', { signal }, 'required'),
  })
  const history = useQuery({
    queryKey: ['notifications', userID, page],
    queryFn: ({ signal }) =>
      api<{ notifications: Notification[]; pagination: PageMeta }>(
        '/notifications?page=' + page,
        { signal },
        'required',
      ),
    enabled: open,
  })
  const mark = useMutation({
    mutationFn: (id?: string) =>
      api(
        id ? '/notifications/' + encodeURIComponent(id) + '/read' : '/notifications/read-all',
        jsonRequest(id ? 'PATCH' : 'POST'),
        'required',
      ),
    onSuccess: async () => {
      await Promise.all([
        cache.invalidateQueries({ queryKey: ['notifications', userID] }),
        cache.invalidateQueries({ queryKey: ['notification-count', userID] }),
      ])
    },
  })
  const unread = count.data?.unread_count ?? 0
  return (
    <div
      className={styles.inbox}
      onKeyDown={(event) => {
        if (event.key === 'Escape') setOpen(false)
      }}
    >
      <button
        type="button"
        className={styles.bell}
        aria-label={unread ? 'Уведомления, непрочитанных: ' + unread : 'Уведомления'}
        aria-expanded={open}
        aria-controls="notely-notifications"
        onClick={() => setOpen(!open)}
      >
        <Icon name="notif" />
        {unread > 0 && <span className={styles.count}>{unread > 99 ? '99+' : unread}</span>}
      </button>
      {open && (
        <section
          id="notely-notifications"
          className={styles.panel + ' ' + ui.section}
          aria-label="Уведомления"
        >
          <header className={ui.actions}>
            <h2>Уведомления</h2>
            {unread > 0 && (
              <button disabled={mark.isPending} onClick={() => mark.mutate(undefined)}>
                Прочитать все
              </button>
            )}
          </header>
          {history.isPending && <p role="status">Загрузка…</p>}
          {(history.error || mark.error) && (
            <p role="alert" className={ui.error}>
              {(history.error ?? mark.error)?.message}
            </p>
          )}
          {history.data?.notifications.length === 0 && <p>Уведомлений пока нет.</p>}
          <div className={ui.rows}>
            {history.data?.notifications.map((item) => (
              <div className={ui.row} key={item.id}>
                <Link
                  to={
                    item.type === 'new_subscriber'
                      ? '/authors/' + item.actor_id
                      : '/publications/' + item.entity_id
                  }
                  onClick={() => {
                    if (!item.is_read) mark.mutate(item.id)
                    setOpen(false)
                  }}
                >
                  <strong>{item.actor?.name ?? 'Пользователь'}</strong>{' '}
                  {messages[item.type] ?? 'отправил уведомление'}
                  {(item.payload?.publication_title || item.payload?.title) && (
                    <p>{item.payload.publication_title ?? item.payload.title}</p>
                  )}
                  <time className={ui.meta} dateTime={item.created_at}>
                    {new Date(item.created_at).toLocaleString('ru-RU')}
                  </time>
                </Link>
                {!item.is_read && (
                  <button
                    aria-label="Отметить прочитанным"
                    disabled={mark.isPending}
                    onClick={() => mark.mutate(item.id)}
                  >
                    ✓
                  </button>
                )}
              </div>
            ))}
          </div>
          <Pagination page={history.data?.pagination} onPage={setPage} />
        </section>
      )}
    </div>
  )
}

export function Notifications() {
  const userID = useSession()?.user.id
  return userID ? <Inbox key={userID} userID={userID} /> : null
}

function Connection({ userID }: { userID: string }) {
  const preferences = useQuery({
    queryKey: ['account', userID],
    queryFn: ({ signal }) =>
      api<{ notification_preferences: NotificationPreferences | null }>(
        '/settings',
        { signal },
        'required',
      ),
  })
  useNotificationSocket(userID, preferences.data?.notification_preferences?.sound_enabled === true)
  return null
}

export function NotificationsConnection() {
  const userID = useSession()?.user.id
  return userID ? <Connection key={userID} userID={userID} /> : null
}
