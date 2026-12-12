import { useMutation } from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router-dom'
import { api, jsonRequest, setSession } from '../../../shared/api'
import { ui } from '../../../shared/ui'
import styles from './password-reset.module.scss'

export function PasswordResetPage({ confirmation = false }: { confirmation?: boolean }) {
  const [params] = useSearchParams()
  const token = params.get('token')
  const action = useMutation({
    mutationFn: (form: FormData) => {
      if (confirmation && form.get('new_password') !== form.get('repeat_password'))
        throw new Error('Пароли не совпадают.')
      return api<{ message: string }>(
        '/auth/password-reset/' + (confirmation ? 'confirm' : 'request'),
        jsonRequest(
          'POST',
          confirmation
            ? { token, new_password: form.get('new_password') }
            : { email: form.get('email') },
        ),
      )
    },
    onSuccess: () => {
      if (confirmation) setSession(null)
    },
  })
  return (
    <main className={styles.screen}>
      <section className={ui.section + ' ' + ui.panel}>
        <header className={ui.heading}>
          <h1>{confirmation ? 'Новый пароль' : 'Восстановление пароля'}</h1>
        </header>
        {confirmation && !token ? (
          <p role="alert">Откройте ссылку из письма или запросите новую.</p>
        ) : action.data ? (
          <p role="status">{action.data.message}</p>
        ) : (
          <form
            className={ui.form}
            onSubmit={(event) => {
              event.preventDefault()
              action.mutate(new FormData(event.currentTarget))
            }}
          >
            {confirmation ? (
              <>
                <label>
                  Новый пароль
                  <input
                    name="new_password"
                    type="password"
                    required
                    minLength={8}
                    maxLength={24}
                    autoComplete="new-password"
                  />
                </label>
                <label>
                  Повторите пароль
                  <input
                    name="repeat_password"
                    type="password"
                    required
                    minLength={8}
                    maxLength={24}
                    autoComplete="new-password"
                  />
                </label>
              </>
            ) : (
              <label>
                Электронная почта
                <input name="email" type="email" required autoComplete="email" />
              </label>
            )}
            <button className={ui.primary} disabled={action.isPending}>
              {confirmation ? 'Сохранить пароль' : 'Отправить ссылку'}
            </button>
            {action.error && (
              <p role="alert" className={ui.error}>
                {action.error.message}
              </p>
            )}
          </form>
        )}
        <div className={ui.actions}>
          <Link to="/login">Ко входу</Link>
          {confirmation && !action.data && (
            <Link to="/forgot-password">Запросить новую ссылку</Link>
          )}
        </div>
      </section>
    </main>
  )
}
