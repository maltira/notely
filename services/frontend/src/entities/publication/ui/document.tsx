import { createElement, Fragment } from 'react'
import type { ReactNode } from 'react'
import type { DocumentNode } from '../model/types'

const blockTags: Record<string, string> = {
  paragraph: 'p',
  blockquote: 'blockquote',
  bulletList: 'ul',
  orderedList: 'ol',
  listItem: 'li',
  codeBlock: 'pre',
}

const markTags: Record<string, string> = {
  bold: 'strong',
  italic: 'em',
  underline: 'u',
  strike: 's',
  code: 'code',
}

function isColor(value: unknown): value is string {
  return (
    typeof value === 'string' &&
    /^#(?:[0-9a-f]{3}|[0-9a-f]{4}|[0-9a-f]{6}|[0-9a-f]{8})$/i.test(value)
  )
}

function linkHref(value: unknown): string | undefined {
  if (typeof value !== 'string') return
  const url = URL.parse(value, window.location.origin)
  if (url?.origin === window.location.origin && url.pathname.startsWith('/media/')) return url.href
  if (url && /^(https?:\/\/)/i.test(value)) return url.href
}

function markText(text: ReactNode, mark: DocumentNode) {
  if (Object.hasOwn(markTags, mark.type)) return createElement(markTags[mark.type], null, text)
  if (mark.type === 'link') {
    const href = linkHref(mark.attrs?.href)
    return href ? <a href={href}>{text}</a> : text
  }
  if (mark.type === 'highlight') {
    const color = mark.attrs?.color
    return <mark style={isColor(color) ? { backgroundColor: color } : undefined}>{text}</mark>
  }
  if (mark.type === 'textStyle' && isColor(mark.attrs?.color)) {
    return <span style={{ color: mark.attrs.color }}>{text}</span>
  }
  return text
}

function renderNode(node: DocumentNode): ReactNode {
  if (node.type === 'text') return node.marks?.reduce<ReactNode>(markText, node.text) ?? node.text
  if (node.type === 'hardBreak') return <br />
  if (node.type === 'horizontalRule') return <hr />
  if (node.type === 'image') {
    const src = linkHref(node.attrs?.src)
    return src ? (
      <img
        src={src}
        alt={typeof node.attrs?.alt === 'string' ? node.attrs.alt : ''}
        loading="lazy"
      />
    ) : null
  }

  const children = node.content?.map((child, index) => (
    <Fragment key={index}>{renderNode(child)}</Fragment>
  ))
  if (node.type === 'heading') {
    const level = node.attrs?.level
    const heading =
      typeof level === 'number' && Number.isInteger(level) ? Math.min(6, Math.max(2, level)) : 2
    return createElement('h' + heading, null, children)
  }
  return Object.hasOwn(blockTags, node.type)
    ? createElement(blockTags[node.type], null, children)
    : children
}

export function PublicationDocument({
  content,
  plainText,
}: {
  content: DocumentNode | null
  plainText: string
}) {
  return content?.type === 'doc' && content.content?.length ? (
    renderNode(content)
  ) : (
    <p>{plainText}</p>
  )
}
