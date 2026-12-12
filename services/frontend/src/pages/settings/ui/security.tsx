import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import QRCode from 'qrcode'
import { api, setSession, updateSessionUser } from '../../../shared/api'
import type { User } from '../../../shared/api'
import { ui } from '../../../shared/ui'
import { editAccount } from '../api/account'
import type { LoginSession } from '../api/account'
import { ActionForm, PasswordInput } from './forms'

function TwoFactor({
  method = 'none',
  reload,
}: {
  method?: User['two_factor_method']
  reload: () => Promise<void>
}) {
  const [setup, setSetup] = useState<{ method: 'email' | 'totp'; secret?: string; qr?: string }>()
  if (method !== 'none')
    return (
      <ActionForm
        label="Отключить 2FA"
        submit={async (values) => {
          const { message } = await editAccount('/2fa/disable', 'POST', {
            password: values.get('password'),
            code: values.get('code'),
          })
          await reload()
          return message
        }}
      >
        <p>Подключено подтверждение {method === 'email' ? 'по почте' : 'через приложение'}.</p>
        <PasswordInput label="Текущий пароль" name="password" />
        <label>
          Код
          <input
            name="code"
            inputMode="numeric"
            autoComplete="one-time-code"
            maxLength={6}
            pattern="[0-9]{6}"
            required={method === 'totp'}
          />
        </label>
        {method === 'email' && (
          <p className={ui.meta}>
            Чтобы получить код, оставьте поле пустым и нажмите «Отключить 2FA».
          </p>
        )}
      </ActionForm>
    )
  if (!setup)
    return (
      <ActionForm
        label="Продолжить"
        submit={async (values) => {
          if (values.get('method') === 'email') {
            await editAccount('/2fa/enable', 'POST', { method: 'email' })
            setSetup({ method: 'email' })
          } else {
            const result = await editAccount<{ secret: string; otpauth_url: string }>(
              '/2fa/totp/setup',
              'POST',
            )
            setSetup({
              method: 'totp',
              secret: result.secret,
              qr: await QRCode.toDataURL(result.otpauth_url, { width: 170 }),
            })
          }
          return ''
        }}
      >
        <label>
          Способ подтверждения
          <select name="method">
            <option value="email">Код на почту</option>
            <option value="totp">Приложение-аутентификатор</option>
          </select>
        </label>
      </ActionForm>
    )
  return (
    <ActionForm
      label="Включить 2FA"
      submit={async (values) => {
        const { message } = await editAccount('/2fa/enable', 'POST', {
          method: setup.method,
          code: values.get('code'),
        })
        setSetup(undefined)
        await reload()
        return message
      }}
    >
      {setup.qr ? (
        <>
          <img
            src={setup.qr}
            width="170"
            height="170"
            alt="QR-код для приложения-аутентификатора"
          />
          <label>
            Ключ для ручного ввода
            <input value={setup.secret} readOnly />
          </label>
        </>
      ) : (
        <p>Код отправлен на вашу почту.</p>
      )}
      <label>
        Код подтверждения
        <input
          name="code"
          inputMode="numeric"
          autoComplete="one-time-code"
          required
          maxLength={6}
          pattern="[0-9]{6}"
        />
      </label>
      <div>
        <button type="button" onClick={() => setSetup(undefined)}>
          Выбрать другой способ
        </button>
      </div>
    </ActionForm>
  )
}

function Sessions({ userID }: { userID: string }) {
  const cache = useQueryClient()
  const key = ['sessions', userID]
  const sessions = useQuery({
    queryKey: key,
    queryFn: ({ signal }) =>
      api<{ sessions: LoginSession[] }>('/settings/sessions', { signal }, 'required'),
  })
  const revoke = useMutation({
    mutationFn: ({ id, current }: { id?: string; current: boolean }) =>
      editAccount('/sessions' + (id ? '/' + id : ''), 'DELETE').then(() => current),
    onSuccess: (current) => {
      if (current) setSession(null)
      else return cache.invalidateQueries({ queryKey: key })
    },
  })
  return (
    <>
      {sessions.isPending && <p role="status">Загрузка сессий…</p>}
      {(sessions.error || revoke.error) && (
        <p className={ui.error} role="alert">
          {(sessions.error ?? revoke.error)?.message}
        </p>
      )}
      <div className={ui.rows}>
        {sessions.data?.sessions.map((session) => (
          <article className={ui.row} key={session.id}>
            <div>
              <strong>{session.device_name || session.user_agent || 'Устройство'}</strong>
              {session.is_current && <p>Текущая сессия</p>}
              <p className={ui.meta}>
                IP {session.ip} · {new Date(session.last_used_at).toLocaleString('ru-RU')}
              </p>
            </div>
            <button
              type="button"
              disabled={revoke.isPending}
              onClick={() => revoke.mutate({ id: session.id, current: session.is_current })}
            >
              Завершить
            </button>
          </article>
        ))}
      </div>
      {sessions.data && (
        <div className={ui.actions}>
          <button
            type="button"
            disabled={revoke.isPending || sessions.data.sessions.length < 2}
            onClick={() => revoke.mutate({ id: 'others', current: false })}
          >
            Выйти на всех остальных устройствах
          </button>
          <button
            type="button"
            disabled={revoke.isPending}
            onClick={() => {
              if (window.confirm('Завершить все сессии, включая текущую?'))
                revoke.mutate({ current: true })
            }}
          >
            Завершить все сессии
          </button>
        </div>
      )}
    </>
  )
}

export function Security({ user, reload }: { user: User; reload: () => Promise<void> }) {
  return (
    <>
      <section className={ui.panel}>
        <h2>Электронная почта</h2>
        <ActionForm
          label="Сменить почту"
          submit={async (values) => {
            const updated = await editAccount<{ user: User }>('/email', 'PATCH', {
              new_email: values.get('email'),
              current_password: values.get('current_password'),
            })
            updateSessionUser(updated.user)
            await reload()
            return 'Почта обновлена.'
          }}
        >
          <label>
            Новая почта
            <input name="email" type="email" required defaultValue={user.email} />
          </label>
          <PasswordInput name="current_password" label="Текущий пароль" />
        </ActionForm>
      </section>
      <section className={ui.panel}>
        <h2>Пароль</h2>
        <ActionForm
          label="Сменить пароль"
          submit={async (values) =>
            (
              await editAccount('/password', 'PATCH', {
                current_password: values.get('current_password'),
                new_password: values.get('new_password'),
              })
            ).message
          }
        >
          <PasswordInput name="current_password" label="Текущий пароль" />
          <PasswordInput name="new_password" label="Новый пароль" fresh />
        </ActionForm>
      </section>
      <section className={ui.panel}>
        <h2>Двухфакторная аутентификация</h2>
        <TwoFactor key={user.two_factor_method} method={user.two_factor_method} reload={reload} />
      </section>
      <section className={ui.panel}>
        <h2>Активные сессии</h2>
        <Sessions userID={user.id} />
      </section>
      <section className={ui.panel}>
        <h2>Удаление аккаунта</h2>
        <ActionForm
          label="Удалить аккаунт"
          submit={async (values) => {
            if (!window.confirm('Удалить аккаунт и его публикации?')) return ''
            await editAccount('/account', 'DELETE', { password: values.get('password') })
            setSession(null)
            return 'Аккаунт удалён.'
          }}
        >
          <PasswordInput name="password" label="Текущий пароль" />
        </ActionForm>
      </section>
    </>
  )
}
