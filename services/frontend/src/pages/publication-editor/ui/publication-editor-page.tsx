import { useCallback, useEffect, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Link,
  Navigate,
  useBeforeUnload,
  useBlocker,
  useNavigate,
  useParams,
  useSearchParams,
} from 'react-router-dom'
import {
  getCategories,
  getPublication,
  PublicationPreview,
  savePublication,
  uploadPublicationImage,
} from '../../../entities/publication'
import type { Publication, PublicationFields } from '../../../entities/publication'
import { useSession } from '../../../features/auth'
import type { User } from '../../../shared/api'
import { Icon } from '../../../shared/ui'
import { referencedMedia } from '../lib/media'
import styles from './editor.module.scss'
import { RichTextEditor } from './rich-text-editor'

const emptyDocument = { type: 'doc', content: [{ type: 'paragraph' }] }

type SaveAction = 'autosave' | 'draft' | 'publish'

function initialFields(publication?: Publication): PublicationFields {
  return {
    title: publication?.title ?? '',
    content: publication?.content ?? emptyDocument,
    categories: publication?.categories.map((category) => category.name) ?? [],
  }
}

function EditorSession({ initial, user }: { initial?: Publication; user: User }) {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const [, setSearchParams] = useSearchParams()
  const [fields, setFields] = useState(() => initialFields(initial))
  const [savedFields, setSavedFields] = useState(fields)
  const [saved, setSaved] = useState(initial)
  const [text, setText] = useState(initial?.plain_text ?? '')
  const [category, setCategory] = useState('')
  const [saving, setSaving] = useState<SaveAction | null>(null)
  const [uploading, setUploading] = useState(false)
  const [failedFields, setFailedFields] = useState<PublicationFields>()
  const [error, setError] = useState('')
  const saveInProgress = useRef(false)
  const uploadInProgress = useRef(false)
  const leaving = useRef(false)
  const [knownMedia] = useState(() => new Set(initial?.media_ids ?? []))
  const [standaloneMedia] = useState(() => {
    if (!initial || initial.is_draft) return []
    const referenced = referencedMedia(initial?.content ?? null)
    return initial.media_ids.filter((id) => !referenced.has(id))
  })

  const draft = initial?.is_draft ?? true
  const dirty = savedFields !== fields
  const categories = useQuery({
    queryKey: ['categories'],
    queryFn: ({ signal }) => getCategories(signal),
  })
  const blocker = useBlocker(
    ({ currentLocation, nextLocation }) =>
      !leaving.current &&
      (dirty || uploading || saving !== null) &&
      currentLocation.pathname !== nextLocation.pathname,
  )

  useBeforeUnload(
    useCallback(
      (event) => {
        if (dirty || uploading || saveInProgress.current) event.preventDefault()
      },
      [dirty, uploading],
    ),
  )

  const save = useCallback(
    async (action: SaveAction, exit: boolean = false) => {
      if (leaving.current || saveInProgress.current || uploadInProgress.current) return

      const isDraft = action !== 'publish'
      const referenced = [...referencedMedia(fields.content)].filter((id) => knownMedia.has(id))
      // автосохранение оставляет файлы доступными для отмены удаления в редакторе
      const retained = action === 'autosave' ? (saved?.media_ids ?? []) : standaloneMedia
      const mediaIDs = [...new Set([...retained, ...referenced])]
      const sameMedia =
        saved?.media_ids.length === mediaIDs.length &&
        mediaIDs.every((id) => saved.media_ids.includes(id))
      const title = fields.title.trim()
      if (!isDraft && (!title || (!text.trim() && mediaIDs.length === 0))) {
        setError('Укажите название и добавьте текст или изображение.')
        return
      }

      saveInProgress.current = true
      setSaving(action)
      setError('')
      setFailedFields(undefined)
      try {
        const publication = await savePublication(
          saved?.id,
          {
            title,
            content: fields.content,
            categories: fields.categories,
            media_ids: sameMedia ? undefined : mediaIDs,
            is_draft: isDraft,
          },
          action === 'autosave',
        )
        setSaved(publication)
        setSavedFields(fields)
        queryClient.setQueryData(['publication', publication.id, user.id], publication)
        void queryClient.invalidateQueries({ queryKey: ['publications'] })
        void queryClient.invalidateQueries({ queryKey: ['categories'] })
        if (exit || !isDraft) {
          leaving.current = true
          navigate(isDraft ? '/drafts' : '/publications/' + publication.id, { replace: true })
        } else if (!saved) {
          setSearchParams({ draft: publication.id }, { replace: true })
        }
      } catch (reason) {
        setFailedFields(fields)
        setError(reason instanceof Error ? reason.message : 'Не удалось сохранить публикацию')
      } finally {
        saveInProgress.current = false
        setSaving(null)
      }
    },
    [
      fields,
      knownMedia,
      navigate,
      queryClient,
      saved,
      setSearchParams,
      standaloneMedia,
      text,
      user.id,
    ],
  )

  useEffect(() => {
    if (!draft || !dirty || saving || uploading || failedFields === fields) return
    const timer = window.setTimeout(() => {
      void save('autosave')
    }, 850)
    return () => window.clearTimeout(timer)
  }, [dirty, draft, failedFields, fields, save, saving, uploading])

  function close() {
    if (saving || uploading) return
    if (draft && dirty) {
      void save('draft', true)
      return
    }
    if (dirty && !window.confirm('Выйти без сохранения изменений?')) return
    leaving.current = true
    navigate(saved?.is_draft === false ? '/publications/' + saved.id : saved ? '/drafts' : '/')
  }

  async function upload(file: File) {
    if (file.size > 10 * 1024 * 1024) throw new Error('Изображение должно быть не больше 10 МБ.')
    if (uploadInProgress.current) throw new Error('Дождитесь загрузки текущего изображения.')
    uploadInProgress.current = true
    setUploading(true)
    try {
      const image = await uploadPublicationImage(file)
      knownMedia.add(image.id)
      return image.url
    } finally {
      uploadInProgress.current = false
      setUploading(false)
    }
  }

  function addCategory() {
    const value = category.trim()
    if (!value || fields.categories.length >= 4) return
    if (fields.categories.some((name) => name.toLowerCase() === value.toLowerCase())) {
      setCategory('')
      return
    }
    setFields((previous) => ({ ...previous, categories: [...previous.categories, value] }))
    setCategory('')
  }

  const locked = saving !== null && saving !== 'autosave'
  const actionDisabled = saving !== null || uploading
  const heading = initial
    ? initial.is_draft
      ? 'Редактирование черновика'
      : 'Редактирование публикации'
    : 'Новая публикация'
  const saveStatus = saving
    ? 'Сохраняем…'
    : error
      ? ''
      : draft && dirty
        ? 'Есть несохранённые изменения'
        : saved?.is_draft
          ? 'Сохранено в черновики'
          : ''

  return (
    <main className={styles.screen}>
      <div className={styles.columns}>
        <section className={styles.form}>
          <header>
            <h1>{heading}</h1>
          </header>
          <label className={styles.field}>
            <span>
              Название <span className={styles.required}>*</span>
            </span>
            <input
              value={fields.title}
              maxLength={200}
              placeholder="Введите название"
              disabled={locked}
              onChange={(event) =>
                setFields((previous) => ({ ...previous, title: event.target.value }))
              }
            />
          </label>
          <div className={styles.field}>
            <p>
              Содержимое <span className={styles.required}>*</span>
            </p>
            <RichTextEditor
              initialContent={initial?.content ?? emptyDocument}
              uploading={uploading}
              locked={locked}
              upload={upload}
              onChange={(content, plainText) => {
                setFields((previous) => ({ ...previous, content }))
                setText(plainText)
              }}
            />
          </div>
          <div className={styles.field}>
            <label htmlFor="publication-category">Категории (до 4)</label>
            <div className={styles.addCategory}>
              <input
                id="publication-category"
                list="publication-categories"
                value={category}
                maxLength={40}
                disabled={locked || fields.categories.length >= 4}
                placeholder="Укажите категорию"
                onChange={(event) => setCategory(event.target.value)}
                onKeyDown={(event) => {
                  if (event.key === 'Enter') {
                    event.preventDefault()
                    addCategory()
                  }
                }}
              />
              <datalist id="publication-categories">
                {categories.data?.map((item) => (
                  <option key={item.id} value={item.name} />
                ))}
              </datalist>
              <button
                type="button"
                disabled={locked || !category.trim() || fields.categories.length >= 4}
                onClick={addCategory}
              >
                <Icon name="add" />
                Добавить
              </button>
            </div>
            {fields.categories.length > 0 && (
              <div className={styles.categories}>
                {fields.categories.map((name) => (
                  <button
                    type="button"
                    key={name}
                    aria-label={'Убрать категорию «' + name + '»'}
                    disabled={locked}
                    onClick={() =>
                      setFields((previous) => ({
                        ...previous,
                        categories: previous.categories.filter((item) => item !== name),
                      }))
                    }
                  >
                    <Icon name="close" />
                    {name}
                  </button>
                ))}
              </div>
            )}
          </div>
        </section>
        <aside aria-label="Предпросмотр карточки">
          <PublicationPreview
            title={fields.title}
            text={text}
            categories={fields.categories}
            author={user.name}
            publishedAt={initial?.created_at}
          />
        </aside>
      </div>
      <footer className={styles.actions}>
        <button type="button" onClick={close} disabled={actionDisabled}>
          Закрыть
        </button>
        <div>
          <p role="status">{saveStatus}</p>
          {draft && (
            <button
              type="button"
              disabled={actionDisabled || (!dirty && !saved)}
              onClick={() => void save('draft', true)}
            >
              <Icon name="archive" />В черновики
            </button>
          )}
          <button
            type="button"
            className={styles.publish}
            disabled={actionDisabled || !fields.title.trim()}
            onClick={() => void save('publish')}
          >
            {draft ? 'Опубликовать' : 'Сохранить изменения'}
            <Icon name="arr-white" />
          </button>
        </div>
      </footer>
      {error && (
        <p role="alert" className={styles.error}>
          {error}
        </p>
      )}
      {blocker.state === 'blocked' && (
        <div className={styles.leave} role="alert">
          <p>
            {saving || uploading
              ? 'Дождитесь окончания сохранения или загрузки.'
              : 'Последние изменения ещё не сохранены.'}
          </p>
          <button type="button" onClick={blocker.reset}>
            Остаться
          </button>
          <button type="button" disabled={actionDisabled} onClick={blocker.proceed}>
            Выйти без сохранения
          </button>
        </div>
      )}
    </main>
  )
}

function EditorEntry({ user, routeID }: { user: User; routeID?: string }) {
  const [search] = useSearchParams()
  const [initialId] = useState(() => routeID ?? search.get('draft') ?? undefined)
  const publication = useQuery({
    queryKey: ['publication', initialId, user.id],
    queryFn: ({ signal }) => getPublication(initialId!, signal),
    enabled: Boolean(initialId),
  })
  if (initialId && publication.isPending)
    return (
      <main className={styles.screen}>
        <p role="status">Загрузка публикации…</p>
      </main>
    )
  if (publication.isError || (publication.data && publication.data.user_id !== user.id)) {
    return (
      <main className={styles.screen}>
        <p role="alert">
          {publication.error?.message ?? 'Эта публикация принадлежит другому автору.'}
        </p>
        <Link to="/publications/me">Мои публикации</Link>
      </main>
    )
  }
  return <EditorSession initial={publication.data} user={user} />
}

export function PublicationEditorPage() {
  const user = useSession()?.user
  const { id } = useParams()
  if (!user) return <Navigate to="/login" replace />
  return <EditorEntry key={id ?? 'new'} routeID={id} user={user} />
}
