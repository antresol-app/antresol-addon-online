// An offer of the hook ways.offers started from the app's title page (a watch
// way with `offerWay`): the ref is read back into what the player is given, the
// stream is opened here, so that one which does not start is told to the app
// while its page is still there, and the player then takes that opened stream.
import { useUser, type ItemDetail, type PlayRequest } from '@antresol/addon-sdk'
import { useEffect } from 'react'
import { useNavigate } from 'react-router'
import { onlinePlay, onlineProgress, onlineSource, onlineStop } from './api'
import { descend, episodeSubtitle, playPath, type OnlineEpisodeRef, type OnlinePlayState } from './OnlineSheet'
import { flushPending } from './pendingProgress'
import type { OnlinePlayResponse } from './types'

/** What the app hands a watch way to start (ItemAction.offerWay, core 0.8.107; an older app hands nothing). */
export interface WayOffer {
  way: string
  ref: string
  voice?: string
  season?: number
  episode?: number
  caps: PlayRequest['caps']
  /** The viewer picked this row (a newer app says so). */
  byHand?: boolean
  fail: (error?: unknown) => void
}

/** How long the episodes of «Следующая серия» are waited for; without them the episode still plays. */
export const EPISODES_WAIT_MS = 5000

const fromBase64 = (s: string): unknown => {
  const bin = atob(s.replace(/-/g, '+').replace(/_/g, '/'))
  return JSON.parse(new TextDecoder().decode(Uint8Array.from(bin, (c) => c.charCodeAt(0))))
}

/**
 * A play ref (internal/online/appref.go): the signed file ref, the quality,
 * and the title the file is of, as its signed part says (refs.go).
 */
export function readRef(encoded: string) {
  try {
    const play = fromBase64(encoded) as { k?: string; r?: string; q?: string }
    if (play.k !== 'p' || typeof play.r !== 'string') return null
    const c = (fromBase64(play.r.split('.')[0]!) as { c?: { t?: number; s?: number; e?: number; src?: string; v?: string } }).c
    if (!c?.t) return null
    return { ref: play.r, quality: play.q ?? '', tmdbId: c.t, season: c.s ?? 0, episode: c.e ?? 0, source: c.src ?? '', voice: c.v ?? '' }
  } catch {
    return null
  }
}

export interface Opened {
  ref: string
  quality: string
  answer: OnlinePlayResponse
}

let opened: Opened | null = null

/** Keeps a stream just opened for the player about to be shown; one no player took is closed. */
export function keepOpened(o: Opened) {
  if (opened) close(opened.answer)
  opened = o
}

export const close = (a: OnlinePlayResponse) => {
  if (a.session) onlineStop(a.session).catch(() => {})
}

/**
 * The stream opened for this file, once; one of another quality is closed, and
 * the player asks for its own.
 */
export function takeOpened(ref: string, quality: string): OnlinePlayResponse | null {
  const o = opened
  if (!o || o.ref !== ref) return null
  opened = null
  if (o.quality === quality) return o.answer
  close(o.answer)
  return null
}

/** The episodes of the season in the offer's source and voice ([]: not known). */
async function episodesOf(tmdbId: number, source: string, voice: string, season: number): Promise<OnlineEpisodeRef[]> {
  const src = await onlineSource('series', tmdbId, source)
  const d = await descend(src.ref, { voice: voice || undefined, season })
  const active = (d.level.voices?.length ? d.level.voices : d.seasons?.voices)?.find((v) => v.active)?.name
  if (voice && active && active !== voice) return []
  return (d.level.episodes ?? []).filter((x) => !x.unsupported).map((x) => ({ season: x.season, episode: x.episode, name: x.name, ref: x.ref }))
}

const within = <T,>(p: Promise<T>, ms: number, otherwise: T): Promise<T> =>
  new Promise((resolve) => {
    const timer = window.setTimeout(() => resolve(otherwise), ms)
    void p.then(resolve, () => resolve(otherwise)).finally(() => window.clearTimeout(timer))
  })

/** Where the profile stopped, in seconds. */
export async function resumePoint(userId: number, kind: 'movie' | 'series', tmdbId: number, season: number, episode: number): Promise<number> {
  // positions kept on this device go first, so the resume point is the newest
  await flushPending(userId, () => true)
  const at = await onlineProgress(kind, tmdbId).then(
    (p) => p.entries.find((x) => x.season === season && x.episode === episode),
    () => undefined,
  )
  return at && !at.finished ? at.positionMs / 1000 : 0
}

async function open(item: ItemDetail, offer: WayOffer, userId: number) {
  const r = readRef(offer.ref)
  const kind = item.kind === 'series' ? 'series' : 'movie'
  const tmdbId = item.tmdbId ?? 0
  if (!r || r.tmdbId !== tmdbId) throw new Error('not a ref of this title')
  const series = kind === 'series'
  const season = series ? r.season || (offer.season ?? 0) : 0
  const episode = series ? r.episode || (offer.episode ?? 0) : 0
  const voice = r.voice || (offer.voice ?? '')
  const listed = series && r.source ? within(episodesOf(tmdbId, r.source, voice, season), EPISODES_WAIT_MS, []) : Promise.resolve([])
  const startSec = await resumePoint(userId, kind, tmdbId, season, episode)
  const answer = await onlinePlay({ ref: r.ref, quality: r.quality, startSec, caps: offer.caps })
  const state: OnlinePlayState = {
    ref: r.ref,
    quality: r.quality,
    title: item.title,
    subtitle: series ? episodeSubtitle(season, episode) : undefined,
    poster: item.poster || undefined,
    season,
    episode,
    source: r.source,
    voice,
    byHand: Boolean(offer.byHand),
    episodes: await listed,
    startSec,
  }
  return { kind, tmdbId, answer, state } as const
}

/** Drawn by the app until the offer has started (`onDone`) or could not (`offer.fail`). */
export function StartOffer({ item, offer, onDone }: { item: ItemDetail; offer: WayOffer; onDone: () => void }) {
  const navigate = useNavigate()
  const userId = useUser()?.id ?? 0
  useEffect(() => {
    let left = false
    open(item, offer, userId).then(
      ({ kind, tmdbId, answer, state }) => {
        if (left) return close(answer)
        keepOpened({ ref: state.ref, quality: state.quality, answer })
        navigate(playPath(kind, tmdbId), { state })
        onDone()
      },
      (e: unknown) => {
        if (!left) offer.fail(e)
      },
    )
    return () => {
      left = true
    }
    // one offer, started once: the app draws a new element for another
  }, [])
  return null
}
