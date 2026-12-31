// /addons/online/play/:kind/:tmdbId — «Смотреть онлайн» in the full-window
// player (the SDK's ui.Player). The picker (OnlineSheet) hands over what to
// play in the router state. Without it (a «Продолжить просмотр» card:
// ?s=&e=&t=) the remembered source, voice and quality are looked up again;
// when that fails — the source or the episode is gone — the title page opens
// with the picker. The app chose that source, not the viewer: when it does
// not list or play, another one in the same voice takes its place, as for a
// tap on an episode (POST x/play's `auto` and `next`). A state handed over
// by the picker or the episode guide plays its own source only.
//
// Progress goes to x/progress every 10 s, on pause and on close, with the
// episode the source lists next. A save the server cannot take now (503,
// offline) is kept on this device and sent again later.
//
// «Продолжить на TV» is the player's own button (its `sendTo`): the play
// answer gives the play ref of what plays (`sendRef`), and the offer carries
// it with the title, so the TV's profile opens the same stream. Until the
// server gave one there is nothing to send and no button.
import { ApiError, core, ui, useUser, yieldSession, type MediaFile, type PlayerProps, type PlayRequest, type StreamPlayback, type UpNext } from '@antresol/addon-sdk'
import { Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigate, useParams, useSearchParams } from 'react-router'
import { ID, onlinePlay, onlineProgress, onlineSource, onlineSources, onlineStop, replaceSourceChoice } from './api'
import { settlePick } from './picks'
import { rank } from './episodes'
import { descend, descendToHabit, episodeSubtitle, fileVoice, notBegun, OnlineSheet, playPath, voicesOf, type Descended, type OnlinePlayState, type OnlineSourcePlay } from './OnlineSheet'
import sheet from './OnlineSheet.module.css'
import styles from './OnlinePlayer.module.css'
import { takeOpened } from './offer'
import { flushPending, saveOnline, usePendingRetry } from './pendingProgress'
import { useT } from './i18n'
import { setTitle as setWindowTitle } from './title'
import type { OnlinePlayRequest, OnlinePlayResponse, OnlineSource } from './types'
import { WATCH_WAY } from './ways'

const { Button, Player, Spinner } = ui

type SendTo = NonNullable<PlayerProps['sendTo']>

type Kind = 'movie' | 'series'

/** The title page with the picker open (its way, run once on load): where a failed resume goes. */
export const pickerHref = (kind: Kind, tmdbId: number) => `/title/${kind}/${tmdbId}?way=${WATCH_WAY}`

// ---------- resuming without the picker ----------

/** What to play in any source: the voice and quality wanted, and the episode (a film: 0, 0). */
interface Want {
  voice: string
  quality: string
  season: number
  episode: number
}

type Down = (ref: string) => Promise<Descended & { habit?: string }>

/** A browsed source as something to play. Throws when it lacks what is wanted. */
function choose(kind: Kind, source: string, d: Descended & { habit?: string }, want: Want): OnlineSourcePlay {
  const lv = d.level
  if (kind === 'movie') {
    if (lv.level !== 'movie') throw new Error('not a film')
    const files = (lv.files ?? []).filter((f) => !f.unsupported)
    const active = (lv.voices ?? []).find((v) => v.active)?.name
    const f = want.voice && !active ? files.find((x) => fileVoice(x) === want.voice) : files[0]
    if (!f || (active && want.voice && active !== want.voice)) throw new Error('voice gone')
    return {
      ref: f.ref,
      quality: f.qualities.includes(want.quality) ? want.quality : '',
      season: 0,
      episode: 0,
      source,
      voice: active || fileVoice(f),
      voices: files.map(fileVoice),
      episodes: [],
    }
  }
  if (lv.level !== 'episodes') throw new Error('not a season')
  const active = voicesActive(d)
  const voice = d.habit || want.voice
  if (voice && active && active !== voice) throw new Error('voice gone')
  const eps = (lv.episodes ?? []).filter((x) => !x.unsupported)
  // an optimistic «next episode» may not exist in this source
  const ep = eps.find((x) => x.season === want.season && x.episode === want.episode)
  if (!ep) throw new Error('episode gone')
  return {
    ref: ep.ref,
    quality: ep.qualities.includes(want.quality) ? want.quality : '',
    subtitle: episodeSubtitle(ep.season, ep.episode),
    season: ep.season,
    episode: ep.episode,
    source,
    voice: active || voice,
    voices: voicesOf(d).map((v) => v.name),
    episodes: eps.map((x) => ({ season: x.season, episode: x.episode, name: x.name, ref: x.ref })),
  }
}

const voicesActive = (d: Descended) =>
  ((d.level.voices?.length ? d.level.voices : d.seasons?.voices) ?? []).find((v) => v.active)?.name ?? ''

/** The error is of the one source, another may play (the server's sourceErr). */
const sourceFailed = (e: unknown) => e instanceof ApiError && [404, 415, 502].includes(e.status)

/** How many sources are browsed at once, and at most: they share the profile's Lampac slots. */
const OTHERS_PARALLEL = 2
const OTHERS_MAX = 8

/** A search for other sources: the list, asked for once, and the ids already asked (the remembered one too). */
interface Seek {
  asked: Set<string>
  list?: OnlineSource[]
}

/**
 * The same film or episode in `voice` from other sources than `skip` and the
 * refused ones, the better picture first: those of the first sources asked
 * that have it. `seek` remembers them, so that the next call goes on with the
 * rest; none left: [].
 */
async function otherSources(kind: Kind, tmdbId: number, seek: Seek, down: Down, want: Want, signal?: AbortSignal): Promise<OnlineSourcePlay[]> {
  seek.list ??= (await onlineSources(kind, tmdbId, signal)).filter((s) => !s.refused).sort((a, b) => rank(b.quality) - rank(a.quality))
  const list = seek.list.filter((s) => !seek.asked.has(s.id)).slice(0, Math.max(0, OTHERS_MAX + 1 - seek.asked.size))
  const one = async (src: OnlineSource) => {
    const d = await down(src.ref)
    const it = choose(kind, src.id, d, want)
    // the very voice: a source that names none is not taken for it
    return (kind === 'series' ? voicesActive(d) : it.voice) === (d.habit || want.voice) ? [it] : []
  }
  for (let i = 0; i < list.length; i += OTHERS_PARALLEL) {
    const asked = list.slice(i, i + OTHERS_PARALLEL)
    asked.forEach((s) => seek.asked.add(s.id))
    const found = (await Promise.all(asked.map((s) => one(s).catch(() => [])))).flat()
    if (found.length > 0 || signal?.aborted) return found
  }
  return []
}

/**
 * The remembered choices of a title played again: its source, voice,
 * season/episode and quality, browsed fresh (refs are never stored). The
 * source's ref is asked for alone (no wait for the list of sources, 3–10
 * s); when that source does not answer, the list decides, and when it cannot
 * be browsed, another with that voice is taken (`others`: the next ones).
 * Throws when anything is gone.
 */
export async function resumeChoice(kind: Kind, tmdbId: number, season: number, episode: number, signal?: AbortSignal): Promise<OnlinePlayState> {
  const prog = await onlineProgress(kind, tmdbId, signal)
  const last = prog.last
  if (!last?.source) throw new Error('nothing remembered')
  const want: Want = {
    voice: last.voice,
    quality: last.quality,
    season: kind === 'series' ? season || last.season : 0,
    episode: kind === 'series' ? episode || last.episode : 0,
  }
  const wanted = { voice: want.voice || undefined, season: want.season, episode: want.episode }
  // an episode not begun starts in the series' habitual voice
  const fresh = kind === 'series' && notBegun(prog.entries ?? [], want.season, want.episode)
  const goDown: Down = (ref) => (fresh ? descendToHabit(tmdbId, ref, wanted, signal) : descend(ref, wanted, signal))
  let src: OnlineSource | undefined
  let d: Descended & { habit?: string }
  try {
    src = await onlineSource(kind, tmdbId, last.source, signal)
    d = await goDown(src.ref)
  } catch (e) {
    if (signal?.aborted) throw e
    src = (await onlineSources(kind, tmdbId, signal)).find((s) => s.id === last.source)
    if (!src) throw new Error('source gone')
    try {
      d = await goDown(src.ref)
    } catch (failure) {
      if (signal?.aborted || !sourceFailed(failure)) throw failure
      const seek: Seek = { asked: new Set([last.source]) }
      const [first, ...others] = await otherSources(kind, tmdbId, seek, goDown, want, signal).catch(() => [])
      if (!first) throw failure
      return { ...first, title: '', others, asked: [...seek.asked] }
    }
  }
  return { ...choose(kind, src.id, d, want), title: '' }
}

/**
 * The first play of an `auto` state: the server may answer with another of the
 * refs named (`played`). The remembered source is asked alone; only when it
 * fails are the others looked for, and they are asked the same way, a few at
 * a time until one plays.
 */
async function playAuto(kind: Kind, tmdbId: number, state: OnlinePlayState, req: OnlinePlayRequest): Promise<{ answer: OnlinePlayResponse; plays: OnlineSourcePlay }> {
  const ask = async (first: OnlineSourcePlay, rest: OnlineSourcePlay[]) => {
    const next = rest.map((x) => x.ref)
    const answer = await onlinePlay({ ...req, ref: first.ref, auto: true, ...(next.length > 0 ? { next } : {}) })
    return { answer, plays: rest.find((x) => x.ref === answer.played) ?? first }
  }
  try {
    return await ask(state, state.others ?? [])
  } catch (e) {
    if (!sourceFailed(e)) throw e
    const want = { voice: state.voice, quality: req.quality ?? '', season: state.season, episode: state.episode }
    const down: Down = (ref) => descend(ref, { voice: state.voice || undefined, season: state.season })
    const seek: Seek = { asked: new Set([state.source, ...(state.asked ?? [])]) }
    for (;;) {
      const [first, ...rest] = await otherSources(kind, tmdbId, seek, down, want).catch(() => [])
      // none plays: the first source's failure is the one to tell
      if (!first) throw e
      try {
        return await ask(first, rest)
      } catch (failure) {
        if (!sourceFailed(failure)) throw e
      }
    }
  }
}

// ---------- the route ----------

export function OnlinePlayer() {
  const t = useT()
  // Video and music never play over each other (ui.Player does not do it).
  useLayoutEffect(() => yieldSession(), [])
  const userId = useUser()?.id ?? 0
  const { kind: rawKind = '', tmdbId: rawId = '' } = useParams()
  const kind: Kind = rawKind === 'series' ? 'series' : 'movie'
  const tmdbId = Number(rawId) || 0
  const location = useLocation()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const given = (location.state ?? null) as OnlinePlayState | null
  const [resumed, setResumed] = useState<OnlinePlayState | null>(null)
  const state = given?.ref ? given : resumed

  // A «Продолжить просмотр» card: find the remembered choices again.
  useEffect(() => {
    if (given?.ref || !tmdbId) return
    const ac = new AbortController()
    const s = Number(params.get('s')) || 0
    const e = Number(params.get('e')) || 0
    const t = Number(params.get('t')) || 0
    // positions kept on this device go first, so the resume point is the newest
    flushPending(userId, () => !ac.signal.aborted)
      .then(() => resumeChoice(kind, tmdbId, s, e, ac.signal))
      .then(
      (st) => setResumed({ ...st, title: given?.title ?? '', poster: given?.poster, startSec: t > 0 ? t : undefined, auto: true }),
      () => !ac.signal.aborted && navigate(pickerHref(kind, tmdbId), { replace: true }),
    )
    return () => ac.abort()
    // the card's title and poster ride along; only a new title or card restarts this
  }, [given?.ref, kind, tmdbId, params, navigate, userId])

  if (!state) {
    // a card: the remembered source is looked up again (a second or so; the whole list, about 10 s, when it is gone)
    return (
      <div className={`${styles.playerFallback} ${sheet.fallback}`}>
        <div className={sheet.searching} role="status">
          <Spinner track className={sheet.spinner} />
          <span>{t('online.searching')}</span>
        </div>
      </div>
    )
  }
  // every navigation is a new session (another file, or the same file in another quality)
  return <OnlineSession key={location.key} kind={kind} tmdbId={tmdbId} state={state} />
}

/** One file or episode: its resume point, then the player. */
function OnlineSession({ kind, tmdbId, state }: { kind: Kind; tmdbId: number; state: OnlinePlayState }) {
  const t = useT()
  const navigate = useNavigate()
  const location = useLocation()
  const userId = useUser()?.id ?? 0
  // positions the server could not take are sent again while this page is open
  usePendingRetry(userId)
  const [startSec, setStartSec] = useState<number | null>(state.startSec ?? null)
  const [picking, setPicking] = useState(false)
  const [title, setTitle] = useState(state.title)
  const quality = useRef(state.quality)
  // what plays: the state handed over, or the source that took its place
  const [live, setLive] = useState(state)
  const liveRef = useRef(state)
  const replaced = useRef(false)
  // the play ref of what plays now (each play answer brings its own: another quality is another ref)
  const [sendRef, setSendRef] = useState<string | undefined>()

  // The resume point of this file or episode (unless the card gave it).
  useEffect(() => {
    if (state.startSec !== undefined) return
    const ac = new AbortController()
    // positions kept on this device go first, so the resume point is the newest
    flushPending(userId, () => !ac.signal.aborted)
      .then(() => onlineProgress(kind, tmdbId, ac.signal))
      .then(
      (p) => {
        const e = p.entries.find((x) => x.season === state.season && x.episode === state.episode)
        setStartSec(e && !e.finished ? e.positionMs / 1000 : 0)
      },
      () => !ac.signal.aborted && setStartSec(0),
    )
    return () => ac.abort()
  }, [kind, tmdbId, state, userId])

  useEffect(() => {
    setWindowTitle(title || t('common.watchOnline'))
  }, [title])
  // opened by a link without the title (the card carries it in the router state)
  useEffect(() => {
    if (state.title) return
    const ac = new AbortController()
    core.getTitle(kind, tmdbId, ac.signal).then(
      (t) => setTitle(t.title),
      () => {},
    )
    return () => ac.abort()
  }, [kind, tmdbId, state.title])

  const idx = live.episodes.findIndex((e) => e.season === live.season && e.episode === live.episode)
  const nextEp = idx >= 0 ? live.episodes[idx + 1] : undefined

  // One saver for the whole session, reading what plays when it saves: a new
  // one would make the player send a last position with the old one, against
  // the source that gave way.
  const saver = useCallback(
    (positionMs: number, durationMs: number, keepalive: boolean) => {
      const s = liveRef.current
      const at = s.episodes.findIndex((e) => e.season === s.season && e.episode === s.episode)
      const after = at >= 0 ? s.episodes[at + 1] : undefined
      return saveOnline(
        userId,
        {
          kind,
          tmdbId,
          season: s.season,
          episode: s.episode,
          positionMs,
          durationMs,
          source: s.source,
          voice: s.voice,
          ...(s.byHand ? { byHand: true } : {}),
          ...(s.voices?.length ? { voices: s.voices } : {}),
          quality: quality.current,
          ...(kind === 'series' && after ? { nextSeason: after.season, nextEpisode: after.episode } : {}),
          ...(kind === 'series' && at >= 0 && !after ? { lastListed: true } : {}),
        },
        keepalive,
      )
    },
    [kind, tmdbId, userId],
  )

  const close = useCallback(() => {
    if (location.key !== 'default' && window.history.length > 1) navigate(-1)
    else navigate(`/title/${kind}/${tmdbId}`, { replace: true })
  }, [location.key, navigate, kind, tmdbId])

  // the picker opens inside the player (full screen stays as it is)
  const otherSource = useCallback(() => setPicking(true), [])

  const stream = useMemo<StreamPlayback>(
    () => ({
      stop: (session, keepalive) => onlineStop(session, keepalive),
      initialQuality: state.quality,
      saveProgress: saver,
      onOtherSource: otherSource,
      onQuality: (q) => (quality.current = q),
    }),
    [state.quality, saver, otherSource],
  )

  const start = useCallback(
    (_f: MediaFile, body: PlayRequest) => {
      const s = liveRef.current
      const asked = typeof body.quality === 'string' ? body.quality : quality.current
      const first = !body.replaceSession && !body.refresh
      // the first play of an offer: its stream is already open
      const ready = first ? takeOpened(s.ref, asked) : null
      const req: OnlinePlayRequest = {
        ref: s.ref,
        quality: asked,
        startSec: body.startSec,
        caps: body.caps,
        replaceSession: body.replaceSession,
        refresh: body.refresh,
      }
      const play = ready
        ? Promise.resolve({ answer: ready, plays: s })
        : first && s.auto
          ? playAuto(kind, tmdbId, s, req)
          : onlinePlay(req).then((answer) => ({ answer, plays: s }))
      return play.then(
        ({ answer, plays }) => {
          if (plays !== s) {
            liveRef.current = { ...s, ...plays, others: undefined, asked: undefined }
            quality.current = plays.quality
            setLive(liveRef.current)
          }
          setSendRef(answer.sendRef || undefined)
          settlePick(s.ref)
          if (s.picked && s.source && !replaced.current) {
            replaced.current = true
            replaceSourceChoice(kind, tmdbId, { provider: s.source, voice: s.voice || undefined, quality: asked || undefined }).catch(() => {})
          }
          return answer
        },
        (e: unknown) => {
          settlePick(s.ref, e ?? new Error('not started'))
          throw e
        },
      )
    },
    [kind, tmdbId],
  )
  // «Продолжить на TV»: this episode or film, from where it is now; a film is sent without season and episode
  const sendTo = useMemo<SendTo | undefined>(
    () =>
      sendRef
        ? {
            online: {
              addon: ID,
              way: WATCH_WAY,
              kind,
              tmdbId,
              ...(kind === 'series' ? { season: live.season, episode: live.episode } : {}),
              ref: sendRef,
              title: title || undefined,
              poster: live.poster,
            },
          }
        : undefined,
    [sendRef, kind, tmdbId, live.season, live.episode, live.poster, title],
  )
  // One part, named after the title (usePlayback loads once per mount).
  const parts = useMemo<MediaFile[]>(() => [{ id: 0, name: title, size: 0, audio: [], subs: [] }], [title])

  const next: UpNext | undefined = nextEp
    ? {
        code: t('online.episodeCode', { season: nextEp.season, episode: nextEp.episode }),
        title: nextEp.name && !/^(серия|episode)\s*\d+$/i.test(nextEp.name.trim()) ? nextEp.name : t('online.episode', { n: nextEp.episode }),
        image: state.poster,
        play: () =>
          navigate(playPath(kind, tmdbId), {
            replace: true,
            state: {
              ...live,
              byHand: false,
              picked: false,
              others: undefined,
              asked: undefined,
              ref: nextEp.ref,
              quality: quality.current,
              title,
              season: nextEp.season,
              episode: nextEp.episode,
              subtitle: episodeSubtitle(nextEp.season, nextEp.episode),
              startSec: undefined,
            } satisfies OnlinePlayState,
          }),
      }
    : undefined

  if (startSec === null) {
    return (
      <div className={`${styles.playerFallback} ${sheet.fallback}`} role="status">
        <Spinner track className={sheet.spinner} />
        <span className="visually-hidden">{t('common.loading')}</span>
      </div>
    )
  }
  return (
    <Suspense fallback={<div className={styles.playerFallback} />}>
      <Player
        itemId={0}
        title={title || t('common.watchOnline')}
        subtitle={live.subtitle}
        artwork={state.poster}
        parts={parts}
        startSec={startSec}
        next={next}
        onClose={close}
        start={start}
        stream={stream}
        sendTo={sendTo}
        suspendKeys={picking}
        overlayOpen={picking}
        topActions={
          <Button size="small" variant="secondary" icon="sliders" onClick={otherSource}>
            {t('online.otherSource')}
          </Button>
        }
        overlay={(root, position) =>
          picking && (
            <OnlineSheet
              kind={kind}
              tmdbId={tmdbId}
              title={title}
              poster={state.poster}
              replace
              playing={{ season: live.season, episode: live.episode, source: live.source, voice: live.voice, position }}
              container={root}
              onClose={() => setPicking(false)}
            />
          )
        }
      />
    </Suspense>
  )
}
