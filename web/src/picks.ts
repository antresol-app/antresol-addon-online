// A source picked by hand in the app's episode guide: the player opens at once,
// and tells the guide here whether the source started.
interface Pick {
  ref: string
  resolve: () => void
  reject: (e: unknown) => void
}

let waiting: Pick | null = null

/** Settles with the first play of ref. */
export function awaitPick(ref: string): Promise<void> {
  waiting?.reject(new Error('another was picked'))
  return new Promise((resolve, reject) => {
    waiting = { ref, resolve, reject }
  })
}

/** The player's word on ref: it plays, or `error`. */
export function settlePick(ref: string, error?: unknown) {
  const p = waiting
  if (p?.ref !== ref) return
  waiting = null
  if (error === undefined) p.resolve()
  else p.reject(error)
}
