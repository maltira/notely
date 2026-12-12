export interface DocumentNode {
  type: string
  text?: string
  attrs?: Record<string, unknown>
  marks?: DocumentNode[]
  content?: DocumentNode[]
}

export interface Publication {
  id: string
  user_id: string
  title: string
  plain_text: string
  content: DocumentNode | null
  categories: { category_id: string; name: string }[]
  author?: { name: string }
  created_at: string
  is_draft: boolean
  is_favorite: boolean
  favorites_count: number
  media_ids: string[]
}

export interface PublicationFields {
  title: string
  content: DocumentNode
  categories: string[]
}

export interface PublicationList {
  publications: Publication[]
  pagination: { page: number; total: number; total_pages: number }
}

export interface Category {
  id: string
  name: string
}
