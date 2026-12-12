import { useMutation } from '@tanstack/react-query'
import type { FormEvent, ReactNode } from 'react'
import { ui } from '../../../shared/ui'

export function ActionForm({
  children,
  submit,
  label,
}: {
  children: ReactNode
  submit: (values: FormData) => Promise<string>
  label: string
}) {
  const action = useMutation({ mutationFn: submit })
  function onSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!action.isPending) action.mutate(new FormData(event.currentTarget))
  }
  return (
    <form className={ui.form} onSubmit={onSubmit}>
      {children}
      <div className={ui.actions}>
        <button className={ui.primary} disabled={action.isPending}>
          {label}
        </button>
      </div>
      {action.error && (
        <p role="alert" className={ui.error}>
          {action.error.message}
        </p>
      )}
      {action.data && <p role="status">{action.data}</p>}
    </form>
  )
}

export function PasswordInput({
  name,
  label,
  fresh = false,
}: {
  name: string
  label: string
  fresh?: boolean
}) {
  return (
    <label>
      {label}
      <input
        name={name}
        type="password"
        autoComplete={fresh ? 'new-password' : 'current-password'}
        required
        minLength={fresh ? 8 : undefined}
        maxLength={fresh ? 24 : undefined}
      />
    </label>
  )
}
