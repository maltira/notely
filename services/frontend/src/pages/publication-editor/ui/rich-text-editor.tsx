import { useState } from 'react'
import { EditorContent, useEditor, useEditorState } from '@tiptap/react'
import type { Editor } from '@tiptap/react'
import { NodeSelection } from '@tiptap/pm/state'
import StarterKit from '@tiptap/starter-kit'
import Image from '@tiptap/extension-image'
import { Color, TextStyle } from '@tiptap/extension-text-style'
import Highlight from '@tiptap/extension-highlight'
import Placeholder from '@tiptap/extension-placeholder'
import type { DocumentNode } from '../../../entities/publication'
import { Icon } from '../../../shared/ui'
import styles from './rich-text.module.scss'

function isPublicationLink(value: string) {
  const url = URL.parse(value, window.location.origin)
  if (!url || value.startsWith('//')) return false
  if (value.startsWith('/media/'))
    return url.origin === window.location.origin && url.pathname.startsWith('/media/')
  return /^https?:\/\//i.test(value) && (url.protocol === 'http:' || url.protocol === 'https:')
}

const extensions = [
  StarterKit.configure({
    heading: { levels: [2, 3] },
    link: {
      autolink: false,
      openOnClick: false,
      linkOnPaste: false,
      isAllowedUri: isPublicationLink,
    },
  }),
  Image.extend({
    parseHTML() {
      return [{ tag: 'img[src^="/media/"]' }]
    },
  }),
  TextStyle,
  Color,
  Highlight.configure({ multicolor: true }),
  Placeholder.configure({ placeholder: 'Введите содержимое публикации' }),
]

const controls = [
  {
    label: 'Полужирный',
    icon: 'Ж',
    active: 'bold',
    run: (editor: Editor) => editor.chain().focus().toggleBold().run(),
  },
  {
    label: 'Курсив',
    icon: 'К',
    active: 'italic',
    run: (editor: Editor) => editor.chain().focus().toggleItalic().run(),
  },
  {
    label: 'Подчёркивание',
    icon: 'Ч',
    active: 'underline',
    run: (editor: Editor) => editor.chain().focus().toggleUnderline().run(),
  },
  {
    label: 'Зачёркивание',
    icon: 'З',
    active: 'strike',
    run: (editor: Editor) => editor.chain().focus().toggleStrike().run(),
  },
  {
    label: 'Маркированный список',
    icon: '• ≡',
    active: 'bulletList',
    run: (editor: Editor) => editor.chain().focus().toggleBulletList().run(),
  },
  {
    label: 'Нумерованный список',
    icon: '1 ≡',
    active: 'orderedList',
    run: (editor: Editor) => editor.chain().focus().toggleOrderedList().run(),
  },
  {
    label: 'Цитата',
    icon: '❝',
    active: 'blockquote',
    run: (editor: Editor) => editor.chain().focus().toggleBlockquote().run(),
  },
  {
    label: 'Блок кода',
    icon: '</>',
    active: 'codeBlock',
    run: (editor: Editor) => editor.chain().focus().toggleCodeBlock().run(),
  },
]

function Toolbar({
  editor,
  upload,
  uploading,
  locked,
}: {
  editor: Editor
  upload: (file: File) => Promise<string>
  uploading: boolean
  locked: boolean
}) {
  const [link, setLink] = useState<string | null>(null)
  const [error, setError] = useState('')
  const selection = useEditorState({
    editor,
    selector: ({ editor }) => ({
      active: controls.map((control) => editor.isActive(control.active)),
      heading: editor.isActive('heading', { level: 2 })
        ? '2'
        : editor.isActive('heading', { level: 3 })
          ? '3'
          : '0',
      textColor: editor.getAttributes('textStyle').color,
      highlight: editor.getAttributes('highlight').color,
    }),
  })

  function applyLink() {
    const href = link?.trim()
    if (!href || !isPublicationLink(href)) {
      setError('Укажите ссылку с http://, https:// или относительный адрес /media/.')
      return
    }
    const selection = editor.state.selection
    const range = editor.chain().focus().extendMarkRange('link')
    const linkedText = { type: 'text', text: href, marks: [{ type: 'link', attrs: { href } }] }
    if (selection instanceof NodeSelection) {
      range.insertContentAt(selection.to, { type: 'paragraph', content: [linkedText] }).run()
    } else if (selection.empty && !editor.isActive('link')) {
      range.insertContent(linkedText).run()
    } else {
      range.setLink({ href }).run()
    }
    setLink(null)
    setError('')
  }

  async function addImage(file: File) {
    setError('')
    try {
      const src = await upload(file)
      editor.chain().focus().setImage({ src, alt: file.name }).run()
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Не удалось загрузить изображение')
    }
  }

  return (
    <div className={styles.toolbar}>
      <div className={styles.controls} role="group" aria-label="Форматирование">
        <select
          aria-label="Стиль абзаца"
          value={selection.heading}
          disabled={locked}
          onChange={(event) => {
            const chain = editor.chain().focus()
            if (event.target.value === '0') chain.setParagraph().run()
            else chain.setHeading({ level: event.target.value === '2' ? 2 : 3 }).run()
          }}
        >
          <option value="0">Абзац</option>
          <option value="2">Заголовок 2</option>
          <option value="3">Заголовок 3</option>
        </select>
        {controls.map((control, index) => (
          <button
            type="button"
            key={control.active}
            title={control.label}
            aria-label={control.label}
            aria-pressed={selection.active[index]}
            disabled={locked}
            onMouseDown={(event) => event.preventDefault()}
            onClick={() => control.run(editor)}
          >
            {control.icon}
          </button>
        ))}
        <label className={styles.color}>
          Текст
          <input
            type="color"
            aria-label="Цвет текста"
            value={selection.textColor || '#151414'}
            disabled={locked}
            onChange={(event) => editor.chain().focus().setColor(event.target.value).run()}
          />
        </label>
        <label className={styles.color}>
          Выделение
          <input
            type="color"
            aria-label="Цвет выделения"
            value={selection.highlight || '#fff29d'}
            disabled={locked}
            onChange={(event) =>
              editor.chain().focus().setHighlight({ color: event.target.value }).run()
            }
          />
        </label>
        {(selection.textColor || selection.highlight) && (
          <button
            type="button"
            disabled={locked}
            onClick={() => editor.chain().focus().unsetColor().unsetHighlight().run()}
          >
            Сбросить цвета
          </button>
        )}
        <button
          type="button"
          disabled={locked}
          onMouseDown={(event) => event.preventDefault()}
          onClick={() => {
            setLink(editor.getAttributes('link').href ?? '')
            setError('')
          }}
        >
          Ссылка
        </button>
        <label className={styles.file} data-disabled={uploading || locked}>
          <Icon name="add" />
          {uploading ? 'Загрузка…' : 'Изображение'}
          <input
            type="file"
            aria-label="Загрузить изображение"
            accept="image/jpeg,image/png,image/webp,image/gif"
            disabled={uploading || locked}
            onChange={(event) => {
              const file = event.currentTarget.files?.[0]
              event.currentTarget.value = ''
              if (file) void addImage(file)
            }}
          />
        </label>
      </div>
      {link !== null && (
        <div className={styles.link}>
          <input
            aria-label="Адрес ссылки"
            placeholder="https://"
            value={link}
            type="text"
            disabled={locked}
            onChange={(event) => setLink(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === 'Enter') {
                event.preventDefault()
                applyLink()
              }
              if (event.key === 'Escape') {
                setLink(null)
                setError('')
                editor.commands.focus()
              }
            }}
          />
          <button type="button" disabled={locked} onClick={applyLink}>
            Применить
          </button>
          <button
            type="button"
            disabled={locked}
            onClick={() => {
              setLink(null)
              setError('')
              editor.commands.focus()
            }}
          >
            Отмена
          </button>
          {editor.isActive('link') && (
            <button
              type="button"
              disabled={locked}
              onClick={() => {
                editor.chain().focus().extendMarkRange('link').unsetLink().run()
                setLink(null)
                setError('')
              }}
            >
              Удалить ссылку
            </button>
          )}
        </div>
      )}
      {error && (
        <p className={styles.error} role="alert">
          {error}
        </p>
      )}
    </div>
  )
}

export function RichTextEditor({
  initialContent,
  onChange,
  upload,
  uploading,
  locked,
}: {
  initialContent: DocumentNode
  onChange: (content: DocumentNode, text: string) => void
  upload: (file: File) => Promise<string>
  uploading: boolean
  locked: boolean
}) {
  const editor = useEditor({
    extensions,
    content: initialContent,
    editorProps: {
      attributes: {
        'aria-label': 'Содержимое публикации',
        role: 'textbox',
        'aria-multiline': 'true',
        lang: 'ru',
      },
    },
    onUpdate: ({ editor }) => onChange(editor.getJSON() as DocumentNode, editor.getText()),
  })
  return (
    <div className={styles.editor} inert={locked}>
      {editor && <Toolbar editor={editor} upload={upload} uploading={uploading} locked={locked} />}
      <EditorContent editor={editor} className={styles.content} />
    </div>
  )
}
