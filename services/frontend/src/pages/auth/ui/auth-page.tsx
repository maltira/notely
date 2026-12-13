import { useState } from 'react'
import type { FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { login, register, verifySecondFactor } from '../../../features/auth'
import type { Challenge } from '../../../features/auth'
import { Icon } from '../../../shared/ui'
import styles from './auth.module.scss'

export function AuthPage({ registration }: { registration: boolean }) {
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [visible, setVisible] = useState(false)
  const [challenge, setChallenge] = useState<Challenge | null>(null)
  const [code, setCode] = useState('')
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const title = challenge
    ? 'Подтверждение входа'
    : registration
      ? 'Создать аккаунт'
      : 'Вход в аккаунт'
  const description = challenge
    ? challenge.two_factor_method === 'email'
      ? 'Введите код из письма.'
      : 'Введите код из приложения-аутентификатора.'
    : registration
      ? 'Укажите ваши данные для регистрации.'
      : 'Введите ваш email и пароль ниже для входа.'
  const passwordMismatch = registration && confirmation.length > 0 && password !== confirmation

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending || (registration && password !== confirmation)) return
    setPending(true)
    setError('')
    try {
      if (challenge) {
        await verifySecondFactor(challenge.challenge_id, code)
      } else {
        const credentials = { email: email.trim(), password }
        const result = registration
          ? await register({ ...credentials, name: name.trim() })
          : await login(credentials)
        if (result) {
          setChallenge(result)
          setPassword('')
        }
      }
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Не удалось выполнить запрос')
    } finally {
      setPending(false)
    }
  }

  return (
    <main className={styles.screen}>
      <form onSubmit={submit} className={styles.panel}>
        <header className={styles.heading}>
          <span className={styles.logo} aria-label="Notely">
            N
          </span>
          <div>
            <h1>{title}</h1>
            <p>{description}</p>
          </div>
        </header>
        <div className={styles.fields}>
          {challenge ? (
            <label>
              Код <span className={styles.required}>*</span>
              <input
                name="code"
                value={code}
                onChange={(event) => setCode(event.target.value)}
                inputMode="numeric"
                autoComplete="one-time-code"
                maxLength={6}
                pattern="[0-9]{6}"
                required
              />
            </label>
          ) : (
            <>
              {registration && (
                <label>
                  Как к вам обращаться? <span className={styles.required}>*</span>
                  <input
                    name="name"
                    value={name}
                    onChange={(event) => setName(event.target.value)}
                    autoComplete="name"
                    placeholder="Введите имя"
                    minLength={2}
                    maxLength={64}
                    required
                  />
                </label>
              )}
              <label>
                Email <span className={styles.required}>*</span>
                <input
                  name="email"
                  value={email}
                  onChange={(event) => setEmail(event.target.value)}
                  type="email"
                  autoComplete="email"
                  placeholder="Введите email"
                  required
                />
              </label>
              <div>
                <label htmlFor="password">
                  Пароль <span className={styles.required}>*</span>
                </label>
                <div className={styles.password}>
                  <input
                    id="password"
                    name="password"
                    value={password}
                    onChange={(event) => setPassword(event.target.value)}
                    type={visible ? 'text' : 'password'}
                    autoComplete={registration ? 'new-password' : 'current-password'}
                    minLength={registration ? 8 : undefined}
                    maxLength={registration ? 24 : undefined}
                    placeholder="Введите пароль"
                    required
                  />
                  <button
                    type="button"
                    aria-label={visible ? 'Скрыть пароль' : 'Показать пароль'}
                    onClick={() => setVisible((value) => !value)}
                  >
                    <Icon name={visible ? 'eye-closed' : 'eye'} />
                  </button>
                </div>
                {!registration && (
                  <Link className={styles.reset} to="/forgot-password">
                    Забыли пароль?
                  </Link>
                )}
              </div>
              {registration && (
                <label>
                  Повторите пароль <span className={styles.required}>*</span>
                  <input
                    name="confirmation"
                    value={confirmation}
                    onChange={(event) => setConfirmation(event.target.value)}
                    type={visible ? 'text' : 'password'}
                    autoComplete="new-password"
                    placeholder="Повторите пароль"
                    aria-invalid={passwordMismatch}
                    aria-describedby={passwordMismatch ? 'password-mismatch' : undefined}
                    required
                  />
                  {passwordMismatch && (
                    <span id="password-mismatch" className={styles.error}>
                      Пароли не совпадают
                    </span>
                  )}
                </label>
              )}
            </>
          )}
          {error && (
            <p className={styles.error} role="alert">
              {error}
            </p>
          )}
        </div>
        <div className={styles.actions}>
          <button
            className={styles.submit}
            disabled={
              pending ||
              (challenge
                ? code.length !== 6
                : !email ||
                  !password ||
                  (registration && (name.trim().length < 2 || password !== confirmation)))
            }
          >
            {pending
              ? 'Подождите…'
              : challenge
                ? 'Подтвердить'
                : registration
                  ? 'Создать аккаунт'
                  : 'Войти'}
            {!pending && <Icon name="arr-white" />}
          </button>
          {challenge ? (
            <button
              type="button"
              className={styles.reader}
              disabled={pending}
              onClick={() => {
                setChallenge(null)
                setCode('')
                setError('')
              }}
            >
              Назад ко входу
            </button>
          ) : (
            <>
              <Link className={styles.reader} to="/">
                Продолжить как читатель
              </Link>
              <p className={styles.alternative}>
                {registration ? 'Уже есть аккаунт?' : 'Нет аккаунта?'}{' '}
                <Link to={registration ? '/login' : '/registration'}>
                  {registration ? 'Войти' : 'Создать новый'}
                </Link>
              </p>
            </>
          )}
        </div>
      </form>
    </main>
  )
}
