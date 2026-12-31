// The addon's own server API, through the core's proxy
// (/api/addons/online/x/…): the sources of a title, a source's levels, play,
// the stream's session, the watch progress, whether the way is offered, and
// the admin's status and setting. The shapes are types.ts's.
import { addonApi, ApiError, locale } from '@antresol/addon-sdk'
import { tr } from './i18n'
import type { LampacCheck, LampacConf, LampacConfSource, LampacSave, LampacSettings, LampacSourceRow, OnlineEntry, OnlineLevel, OnlinePlayRequest, OnlinePlayResponse, OnlineProgress, OnlineProgressSave, OnlineSettings, OnlineSource, OnlineStatus, SearchTitle } from './types'

export const ID = 'online'
const api = addonApi(ID)

/** `?a=1&b=x` of the given values (none: ''); an empty one is left out. */
const qs = (params: Record<string, string | number>): string => {
  const p = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== '') p.set(k, String(v))
  const s = p.toString()
  return s ? `?${s}` : ''
}

/**
 * A call that has to outlive the page (the last position, the stream's
 * stop, sent as the page is leaving). The SDK's `addonApi` has no
 * `keepalive`, so it goes to the same path under the proxy itself, with
 * what the app's own calls send: JSON, the session cookie, the language.
 */
async function leaving(method: 'PUT' | 'DELETE', path: string, body: unknown): Promise<void> {
  let res: Response
  try {
    res = await fetch(`/api/addons/${ID}/x/${path}`, {
      method,
      credentials: 'same-origin',
      keepalive: true,
      headers: { Accept: 'application/json', 'Content-Type': 'application/json', 'Accept-Language': locale().slice(0, 2) },
      body: JSON.stringify(body),
    })
  } catch {
    throw new ApiError(0, tr('common.genericError'))
  }
  if (res.ok) return
  const said = (await res.json().catch(() => null)) as { error?: unknown } | null
  throw new ApiError(res.status, typeof said?.error === 'string' ? said.error : tr('common.genericError'))
}

// --- «Смотреть онлайн» (adults only; 404 while it is off) ---
/** The working online sources of a title (the server asks them all: about 10 s). */
export const onlineSources = (kind: 'movie' | 'series', tmdbId: number, signal?: AbortSignal) =>
  api.get<{ sources: OnlineSource[] }>(`sources${qs({ kind, tmdbId })}`, signal).then((r) => r.sources ?? [])
/** One remembered source of a title, without waiting for the whole list (a resume). */
export const onlineSource = (kind: 'movie' | 'series', tmdbId: number, source: string, signal?: AbortSignal) =>
  api.get<{ source: OnlineSource }>(`source${qs({ kind, tmdbId, source })}`, signal).then((r) => r.source)
/** One level of a source: voices, seasons, episodes, files or titles to pick from. */
export const onlineBrowse = (ref: string, signal?: AbortSignal) => api.get<OnlineLevel>(`browse${qs({ ref })}`, signal)
/**
 * Resolves a file ref and opens a proxy session; the answer is the player's play
 * answer (mode 'stream') and the play ref a TV takes the title over by (`sendRef`).
 */
export const onlinePlay = (body: OnlinePlayRequest) => api.post<OnlinePlayResponse>('play', body)
/**
 * The source just picked in the addon's picker takes the place of the one the
 * app remembers for the title, if it remembers any (its own path: the SDK has
 * no call for it).
 */
export async function replaceSourceChoice(kind: 'movie' | 'series', tmdbId: number, choice: { provider: string; voice?: string; quality?: string }): Promise<void> {
  const path = `/api/tracking/${kind}/${tmdbId}/choice`
  const res = await fetch(path, { credentials: 'same-origin', headers: { Accept: 'application/json' } })
  const was = res.ok ? ((await res.json()) as { choice?: unknown }).choice : null
  if (!was) return
  await fetch(path, {
    method: 'PUT',
    credentials: 'same-origin',
    headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
    body: JSON.stringify({ kind: 'online', ...choice }),
  })
}
/** Closes the stream's proxy session (`keepalive`: the page is leaving). */
export const onlineStop = (session: string, keepalive = false): Promise<void> =>
  keepalive ? leaving('DELETE', `media/${encodeURIComponent(session)}`, {}) : api.del<void>(`media/${encodeURIComponent(session)}`)
export const onlineProgress = (kind: 'movie' | 'series', tmdbId: number, signal?: AbortSignal) =>
  api.get<OnlineProgress>(`progress${qs({ kind, tmdbId })}`, signal)
/** The one of a source's voices the profile goes on with in the series ('': none of them, no habit, an older server). */
export const onlineHabit = (tmdbId: number, voices: string[], signal?: AbortSignal) => {
  const p = new URLSearchParams({ kind: 'series', tmdbId: String(tmdbId) })
  for (const v of voices) p.append('voice', v)
  return api.get<{ voice?: string }>(`habit?${p}`, signal).then((r) => r.voice ?? '')
}
/**
 * «Моя отметка»: what a Family wrote over the profile's own place
 * in this title goes back to it (the place it went back to). A 409 «Своего места
 * здесь нет» says there is nothing to go back to (not that the title is gone).
 * This is the addon's own rows only: a title that is in the library as well has
 * its own restore in the core (POST /api/progress/{itemId}/own), which the SDK
 * does not give an addon's web part; the first position the player saves after
 * it writes the profile's own place into the library too.
 */
export const restoreOwn = (kind: 'movie' | 'series', tmdbId: number) => api.post<OnlineEntry>('progress/own', { kind, tmdbId })
export const saveOnlineProgress = (p: OnlineProgressSave, keepalive = false): Promise<void> =>
  keepalive ? leaving('PUT', 'progress', p) : api.put<void>('progress', p)
/** Whether the way is offered: «Смотреть онлайн» is on and the sources are configured. */
export const onlineAvailable = (signal?: AbortSignal) => api.get<{ available: boolean }>('available', signal).then((r) => r.available === true)

/** The films and series TMDB knows by that name (the app protocol's search; 404 while the way is off). */
export const searchTitles = (q: string, signal?: AbortSignal) => api.get<{ titles: SearchTitle[] }>(`app/search${qs({ q })}`, signal).then((r) => r.titles ?? [])

// --- the admin's ---
/** Is the sidecar there, how many sources it lists (answers whatever the setting). */
export const onlineStatus = (signal?: AbortSignal) => api.get<OnlineStatus>('admin/status', signal)
export const onlineSettings = (signal?: AbortSignal) => api.get<OnlineSettings>('admin/settings', signal)
export const saveOnlineSettings = (enabled: boolean) => api.put<OnlineSettings>('admin/settings', { enabled })
/** «Настройки»: the Lampac address, account and waits. */
export const lampacSettings = (signal?: AbortSignal) => api.get<LampacSettings>('admin/lampac', signal)
export const saveLampacSettings = (body: LampacSave) => api.put<LampacSettings>('admin/lampac', body)
/** «Проверить»: a real, signed-in request to Lampac with these values (nothing saved). */
export const checkLampac = (body: LampacSave) => api.post<LampacCheck>('admin/lampac/check', body)
/** Lampac's sources with the admin's choice, in the order they are offered. */
export const lampacSources = (signal?: AbortSignal) => api.get<{ sources: LampacSourceRow[] }>('admin/lampac/sources', signal).then((r) => r.sources ?? [])
export const saveLampacSources = (order: string[], off: string[]) => api.put<void>('admin/lampac/sources', { order, off })
/** Lampac's own init.conf: its sources' accounts and the proxy; each change answers with the file as it is now. `secret` and `password` left out keep the saved ones. */
export const lampacConf = (signal?: AbortSignal) => api.get<LampacConf>('admin/lampac/conf', signal)
export const saveLampacConfSource = (body: Omit<LampacConfSource, 'secretSet'> & { secret?: string }) => api.put<LampacConf>('admin/lampac/conf/source', body)
export const removeLampacConfSource = (name: string) => api.del<LampacConf>(`admin/lampac/conf/source/${encodeURIComponent(name)}`)
export const saveLampacConfProxy = (body: { url: string; username: string; password?: string }) => api.put<LampacConf>('admin/lampac/conf/proxy', body)
