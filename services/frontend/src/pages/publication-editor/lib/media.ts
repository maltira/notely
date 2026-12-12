import type { DocumentNode } from '../../../entities/publication'

const uploadedFileName = /\/([0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12})\.webp$/

export function referencedMedia(content: DocumentNode | null): Set<string> {
  const ids = new Set<string>()
  function visit(node: DocumentNode) {
    const src = node.attrs?.src
    if (node.type === 'image' && typeof src === 'string' && src.startsWith('/media/')) {
      const id = uploadedFileName.exec(src)?.[1]
      if (id) ids.add(id)
    }
    node.content?.forEach(visit)
  }
  if (content) visit(content)
  return ids
}
