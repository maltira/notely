import { api } from '../../../shared/api'
import type { Access } from '../../../shared/api'

import type { Category, Publication, PublicationFields, PublicationList } from '../model/types'

type PublicationWrite = PublicationFields & { is_draft: boolean; media_ids?: string[] }

export async function savePublication(
  id: string | undefined,
  fields: PublicationWrite,
  autosave: boolean,
) {
  const response = await api<{ publication: Publication }>(
    id ? '/publications/' + encodeURIComponent(id) : '/publications',
    {
      method: id ? 'PATCH' : 'POST',
      body: JSON.stringify(id ? { ...fields, is_autosave: autosave } : fields),
    },
    'required',
  )
  return response.publication
}

export async function uploadPublicationImage(file: File) {
  const body = new FormData()
  body.append('purpose', 'publication')
  body.append('file', file)
  const { media } = await api<{ media: { id: string; url: string } }>(
    '/media/upload',
    { method: 'POST', body },
    'required',
  )
  return media
}

export function listPublications(
  path: string,
  access: Access,
  params: URLSearchParams,
  signal?: AbortSignal,
) {
  return api<PublicationList>(path + '?' + params, { signal }, access)
}

export async function getPublication(id: string, signal?: AbortSignal) {
  const response = await api<{ publication: Publication }>(
    '/publications/' + encodeURIComponent(id),
    { signal },
    'optional',
  )
  return response.publication
}

export async function getCategories(signal?: AbortSignal) {
  const { groups } = await api<{ groups: { categories: Category[] }[] }>('/categories', { signal })
  return groups.flatMap((group) => group.categories)
}

export function setFavorite(id: string, favorite: boolean) {
  return api<Pick<Publication, 'is_favorite' | 'favorites_count'>>(
    '/publications/' + encodeURIComponent(id) + '/favorite',
    { method: favorite ? 'POST' : 'DELETE' },
    'required',
  )
}
