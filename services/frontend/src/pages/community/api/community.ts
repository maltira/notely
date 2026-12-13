import { api } from '../../../shared/api'
import type { PageMeta } from '../../../shared/ui'

export type Author = {
  id: string
  name: string
  description?: string
  avatar_url?: string
  is_subscribed: boolean
  followers_count?: number
  following_count?: number
}

export async function listPeople(view: string, page: number, search: string, signal: AbortSignal) {
  const params = new URLSearchParams({ page: String(page), search })
  if (view === 'authors') {
    const result = await api<{ authors: Author[]; pagination: PageMeta }>(
      '/authors?' + params,
      { signal },
      'optional',
    )
    return { people: result.authors, pagination: result.pagination }
  }
  const result = await api<{
    subscriptions?: { user: Author; is_subscribed: boolean }[]
    subscribers?: { user: Author; is_subscribed: boolean }[]
    pagination: PageMeta
  }>('/' + view + '?' + params, { signal }, 'required')
  return {
    people: (result.subscriptions ?? result.subscribers ?? []).map(({ user, is_subscribed }) => ({
      ...user,
      is_subscribed,
    })),
    pagination: result.pagination,
  }
}

export async function getAuthor(id: string, signal: AbortSignal) {
  const { author } = await api<{ author: Author }>(
    '/authors/' + encodeURIComponent(id),
    { signal },
    'optional',
  )
  return author
}

export function changeSubscription(id: string, subscribed: boolean) {
  return api(
    '/subscriptions/' + encodeURIComponent(id),
    { method: subscribed ? 'DELETE' : 'POST' },
    'required',
  )
}
