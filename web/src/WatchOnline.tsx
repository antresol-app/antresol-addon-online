// «Смотреть онлайн» under «Поиск»'s library results (searchBlocks, adds:
// false: the app leaves it out while another addon's block adds the same
// titles): the films and series of x/app/search as the app's poster shelf,
// each card a link to the title's page. The SDK has no poster card or rail,
// so they are drawn here as the core's Card and Shelf are.
import { core, titlePath, ui, type SearchBlock } from '@antresol/addon-sdk'
import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { Link } from 'react-router'
import { searchTitles } from './api'
import { useT } from './i18n'
import type { SearchTitle } from './types'
import styles from './WatchOnline.module.css'
import { useOffered } from './ways'

const { IconButton, Skeleton } = ui

type Props = Parameters<SearchBlock['element']>[0]

/** The page's filters this block answers, and the kind each takes ('': both). */
const KINDS: Partial<Record<Props['scope'], SearchTitle['kind'] | ''>> = { all: '', movies: 'movie', series: 'series' }

/** A pasted link is not a title. */
const LINK = /^https?:\/\//i

export function WatchOnline({ q, scope }: Props) {
  const offered = useOffered()
  const kind = KINDS[scope]
  const query = offered && kind !== undefined && !LINK.test(q) ? q : ''
  const [answer, setAnswer] = useState<{ q: string; titles: SearchTitle[] } | null>(null)
  useEffect(() => {
    if (!query) return setAnswer(null)
    const ac = new AbortController()
    searchTitles(query, ac.signal).then(
      (titles) => !ac.signal.aborted && setAnswer({ q: query, titles }),
      () => !ac.signal.aborted && setAnswer({ q: query, titles: [] }),
    )
    return () => ac.abort()
  }, [query])

  if (!query) return null
  // the library's own are in the results above
  const titles = (answer?.titles ?? []).filter((x) => !x.inLibrary && (!kind || x.kind === kind))
  // the last answer stays while the next is asked, as the library's results do
  if (titles.length > 0) return <Titles titles={titles} />
  return answer?.q === query ? null : <Loading />
}

/** The shelf: a row that scrolls, with the app's round chevrons for a mouse. */
function Titles({ titles }: { titles: SearchTitle[] }) {
  const t = useT()
  const id = useId()
  const list = useRef<HTMLUListElement>(null)
  const [edges, setEdges] = useState({ start: true, end: true })
  const measure = useCallback(() => {
    const el = list.current
    if (!el) return
    const next = { start: el.scrollLeft <= 4, end: el.scrollLeft >= el.scrollWidth - el.clientWidth - 4 }
    setEdges((e) => (e.start === next.start && e.end === next.end ? e : next))
  }, [])
  useLayoutEffect(measure)
  useLayoutEffect(() => {
    if (!list.current || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(measure)
    ro.observe(list.current)
    return () => ro.disconnect()
  }, [measure])
  const page = (dir: 1 | -1) => {
    const el = list.current
    if (!el) return
    const reduce = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    el.scrollBy({ left: dir * el.clientWidth * 0.85, behavior: reduce ? 'auto' : 'smooth' })
  }
  const pager = (dir: 1 | -1) => (
    <IconButton
      icon={dir < 0 ? 'chevronLeft' : 'chevronRight'}
      label={t(dir < 0 ? 'common.back' : 'common.forward')}
      material="glass"
      className={`${styles.pager} ${dir < 0 ? styles.prev : styles.next}`}
      // for the pointer only: the keyboard goes through the cards
      aria-hidden="true"
      tabIndex={-1}
      hidden={dir < 0 ? edges.start : edges.end}
      onClick={() => page(dir)}
    />
  )
  return (
    <section className={styles.shelf} aria-labelledby={id}>
      <h2 id={id} className={styles.heading}>
        {t('common.watchOnline')}
      </h2>
      <div className={styles.viewport}>
        <ul ref={list} className={styles.list} aria-labelledby={id} onScroll={measure}>
          {titles.map((x) => (
            <li key={`${x.kind}-${x.tmdbId}`} className={styles.cell}>
              <TitleCard title={x} />
            </li>
          ))}
        </ul>
        {pager(-1)}
        {pager(1)}
      </div>
    </section>
  )
}

function TitleCard({ title }: { title: SearchTitle }) {
  const src = core.imageUrl(title.poster, 480)
  const [failed, setFailed] = useState(false)
  return (
    <Link to={titlePath(title)} className={styles.card}>
      <div className={styles.media}>
        {src && !failed ? (
          <img src={src} alt="" loading="lazy" decoding="async" draggable={false} onError={() => setFailed(true)} />
        ) : (
          <span className={styles.fallback} aria-hidden>
            {title.title}
          </span>
        )}
      </div>
      <div className={styles.meta}>
        <span className={styles.name}>{title.title}</span>
        {title.year ? <span className={styles.year}>{title.year}</span> : null}
      </div>
    </Link>
  )
}

/** The shelf's shape while the first answer is on its way. */
function Loading() {
  const t = useT()
  return (
    <div className={`${styles.shelf} ${styles.late}`} role="status" aria-busy="true">
      <span className="visually-hidden">{t('common.loading')}</span>
      <Skeleton tone="soft" className={styles.skeletonHeading} />
      <ul className={styles.list} aria-hidden="true">
        {[0, 1, 2, 3, 4, 5, 6].map((i) => (
          <li key={i} className={styles.cell}>
            <Skeleton className={styles.skeletonPoster} />
          </li>
        ))}
      </ul>
    </div>
  )
}
