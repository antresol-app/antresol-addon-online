// The episode guide's player of the online sources (episodeActions, kind
// online): an online source opens the online player (with the episodes of
// the same provider and voice, for «Следующая серия»). «Другие источники…»
// opens the online picker on that episode. Nothing is offered to a kid, nor
// while the way is off or still being asked (the guide then has no player
// for the kind: its online sources are not playable, as without the addon).
import { useUser, useWatchWay, type EpisodeCtx, type EpisodePlay, type EpisodeSource, type TitleEpisode } from '@antresol/addon-sdk'
import { useEffect, useRef } from 'react'
import { useNavigate } from 'react-router'
import { onlinePlay } from './api'
import { close, keepOpened, resumePoint } from './offer'
import { episodeSubtitle, playPath, type OnlinePlayState } from './OnlineSheet'
import { awaitPick } from './picks'
import type { OnlinePlayRequest } from './types'
import { useOnlineSheet, WATCH_WAY } from './ways'

/** The kinds a tap prefers once the profile chose the online way last. */
const PREFER = ['online'] as const

/** What a newer app says of a start (core 0.8.117); it takes back whether the source plays. */
type PlayHow = { byHand: boolean; caps: OnlinePlayRequest['caps'] }

/** «2160p» and «4K» over «1080p» over an unknown quality (mostly Full HD) over «720p», as the guide ranks them. */
export const rank = (q = '') => (/2160|4k|uhd/i.test(q) ? 4 : /1080/.test(q) ? 3 : /720/.test(q) ? 2 : /480/.test(q) ? 1 : 2.5)

/** The other providers' sources of the episode in src's voice and language, the better picture first. */
function othersOf(ep: TitleEpisode, src: EpisodeSource): EpisodeSource[] {
  const key = (s: EpisodeSource) => `${s.meta.voice || s.meta.studios?.[0] || s.meta.audio || ''}\n${s.meta.lang ?? ''}`
  return ep.sources
    .filter((s) => s.kind === 'online' && s.ref !== src.ref && s.meta.providerId !== src.meta.providerId && key(s) === key(src))
    .sort((a, b) => rank(b.quality) - rank(a.quality))
    .slice(0, 8)
}

export function useOnlineEpisodePlay(ctx: EpisodeCtx): EpisodePlay | null {
  const { kind, tmdbId, title, poster, episodes, choice } = ctx
  const navigate = useNavigate()
  const user = useUser()
  const way = useWatchWay()
  const online = useOnlineSheet({ kind, tmdbId, title, poster })
  // a newer start, or leaving the page, ends the one before
  const turn = useRef(0)
  useEffect(
    () => () => {
      turn.current++
    },
    [],
  )
  // a kid plays only the library (the guide does that itself); online is for
  // the profiles the way is offered to
  if (!user || user.isKid || !online.available) return null

  const stateOf = (ep: TitleEpisode, src: EpisodeSource): OnlinePlayState => {
    const provider = src.meta.providerId ?? ''
    const voice = src.meta.voice ?? ''
    const same = (s: EpisodeSource) => s.kind === 'online' && (s.meta.providerId ?? '') === provider && (s.meta.voice ?? '') === voice
    const list = episodes.flatMap((e) => {
      const s = e.sources.find(same)
      return s ? [{ season: e.season, episode: e.number, name: e.name, ref: s.ref }] : []
    })
    const series = kind === 'series'
    return {
      ref: src.ref,
      // the choice's quality when this source has it; else the server's default
      quality: choice?.quality && choice.quality === src.quality ? choice.quality : '',
      title,
      subtitle: series ? episodeSubtitle(ep.season, ep.number) : undefined,
      poster,
      season: series ? ep.season : 0,
      episode: series ? ep.number : 0,
      source: provider,
      voice,
      voices: [...new Set(ep.sources.filter((s) => s.kind === 'online' && (s.meta.providerId ?? '') === provider).map((s) => s.meta.voice ?? '').filter(Boolean))],
      episodes: list,
    }
  }

  const playOnline = (ep: TitleEpisode, src: EpisodeSource, how?: PlayHow): void | Promise<void> => {
    const mine = ++turn.current
    const state = stateOf(ep, src)
    if (!how) return void navigate(playPath(kind, tmdbId), { state })
    if (how.byHand) {
      // the player opens at once and says a failure itself; whether it plays is known there
      const plays = awaitPick(state.ref)
      navigate(playPath(kind, tmdbId), { state: { ...state, byHand: true } })
      return plays
    }
    // a tap: the stream is opened first, so that one which does not start leaves the page as it is
    return (async () => {
      const startSec = await resumePoint(user.id, kind, tmdbId, state.season, state.episode)
      const answer = await onlinePlay({ ref: state.ref, quality: state.quality, startSec, caps: how.caps, auto: true, next: othersOf(ep, src).map((s) => s.ref) })
      if (mine !== turn.current) {
        close(answer)
        throw new Error('left')
      }
      const other = answer.played ? ep.sources.find((s) => s.ref === answer.played) : undefined
      const plays = other ? stateOf(ep, other) : state
      keepOpened({ ref: plays.ref, quality: plays.quality, answer })
      navigate(playPath(kind, tmdbId), { state: { ...plays, startSec } })
    })()
  }

  const play = (ep: TitleEpisode, src: EpisodeSource, how?: PlayHow) => (src.kind === 'online' ? playOnline(ep, src, how) : undefined)

  const other = (ep: TitleEpisode) => online.openAt({ season: ep.season, episode: ep.number })

  const node = <>{online.sheet}</>
  return { play, other, node, prefer: way === WATCH_WAY ? PREFER : undefined }
}
