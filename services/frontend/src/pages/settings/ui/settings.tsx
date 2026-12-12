import { useQuery, useQueryClient } from '@tanstack/react-query'
import { NavLink, Navigate, useParams } from 'react-router-dom'
import { useSession } from '../../../features/auth'
import { api } from '../../../shared/api'
import { updateAppearance, useAppearance } from '../../../shared/appearance'
import { ui } from '../../../shared/ui'
import { editAccount } from '../api/account'
import type { Account, Preferences } from '../api/account'
import { ActionForm } from './forms'
import { Profile } from './profile'
import { Security } from './security'

const sections = {
  profile: 'Профиль',
  security: 'Безопасность',
  appearance: 'Внешний вид',
  notifications: 'Уведомления',
}
const options: [keyof Preferences, string][] = [
  ['on_new_subscriber', 'Новый подписчик'],
  ['on_new_publication', 'Новая публикация автора'],
  ['on_publication_favorited', 'Мою публикацию сохранили'],
  ['sound_enabled', 'Звук уведомлений'],
]

function Appearance() {
  const appearance = useAppearance()
  return (
    <div className={ui.form}>
      <label>
        Тема
        <select
          value={appearance.theme}
          onChange={(event) =>
            updateAppearance({ theme: event.target.value as typeof appearance.theme })
          }
        >
          <option value="system">Системная</option>
          <option value="light">Светлая</option>
          <option value="dark">Тёмная</option>
        </select>
      </label>
      <label>
        Вид ленты
        <select
          value={appearance.wide ? 'single' : 'multi'}
          onChange={(event) => updateAppearance({ wide: event.target.value === 'single' })}
        >
          <option value="multi">Плитка</option>
          <option value="single">Список</option>
        </select>
      </label>
      <label>
        <input
          type="checkbox"
          checked={!appearance.greetingHidden}
          onChange={(event) => updateAppearance({ greetingHidden: !event.target.checked })}
        />
        Показывать приветствие в меню
      </label>
    </div>
  )
}

export function SettingsPage() {
  const user = useSession()?.user
  const cache = useQueryClient()
  const { section = 'profile' } = useParams()
  const key = ['account', user?.id]
  const account = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => api<Account>('/settings', { signal }, 'required'),
    enabled: Boolean(user) && section !== 'appearance',
  })
  const reload = () => cache.invalidateQueries({ queryKey: key })
  if (!user) return <Navigate replace to="/login" />
  if (!Object.hasOwn(sections, section)) return <Navigate replace to="/settings/profile" />
  const preferences = account.data?.notification_preferences
  return (
    <section className={ui.section}>
      <header className={ui.heading}>
        <h1>Настройки</h1>
      </header>
      <nav className={ui.actions} aria-label="Разделы настроек">
        {Object.entries(sections).map(([path, label]) => (
          <NavLink className={ui.button} key={path} to={'/settings/' + path}>
            {label}
          </NavLink>
        ))}
      </nav>
      {section === 'appearance' ? (
        <Appearance />
      ) : account.isPending ? (
        <p role="status">Загрузка настроек…</p>
      ) : account.error ? (
        <p role="alert" className={ui.error}>
          {account.error.message}
        </p>
      ) : section === 'profile' ? (
        <Profile user={account.data.user} reload={reload} />
      ) : section === 'security' ? (
        <Security user={account.data.user} reload={reload} />
      ) : preferences ? (
        <ActionForm
          label="Сохранить уведомления"
          submit={async (values) => {
            await editAccount(
              '/notifications',
              'PATCH',
              Object.fromEntries(options.map(([key]) => [key, values.has(key)])),
            )
            await reload()
            return 'Настройки уведомлений сохранены.'
          }}
        >
          {options.map(([key, label]) => (
            <label key={key}>
              <input type="checkbox" name={key} defaultChecked={preferences[key]} />
              {label}
            </label>
          ))}
        </ActionForm>
      ) : (
        <p role="status">
          Настройки уведомлений временно недоступны.{' '}
          <button onClick={() => void account.refetch()}>Повторить</button>
        </p>
      )}
    </section>
  )
}
