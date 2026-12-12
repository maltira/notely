import { Navigate } from 'react-router-dom'
import { useSession } from '../../features/auth'
import { AuthPage } from '../../pages/auth'

export function AuthRoute({ registration = false }: { registration?: boolean }) {
  return useSession() ? (
    <Navigate to="/" replace />
  ) : (
    <AuthPage key={String(registration)} registration={registration} />
  )
}
