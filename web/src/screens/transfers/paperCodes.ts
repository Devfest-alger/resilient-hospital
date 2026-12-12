// The codes of a paper record (#46), as internal/paper/parts.go writes them:
// "HP:<tag>:<i>/<n>:<piece>". Scanned in any order, they are grouped by
// entry here; the gateway checks everything again.

export interface Place {
  tag: string
  i: number
  n: number
}

const pattern = /^HP:([0-9A-F]{6}):([1-9])\/([1-9]):./s

export function placeOf(code: string): Place | null {
  const m = pattern.exec(code)
  if (!m) return null
  const i = Number(m[2])
  const n = Number(m[3])
  return i <= n ? { tag: m[1], i, n } : null
}

export interface Group {
  tag: string
  n: number
  codes: (string | undefined)[] // by place, 1 to n
}

/** Adds a scanned code; returns the groups unchanged if it is not ours or already there. */
export function addCode(groups: Group[], code: string): { groups: Group[]; added: boolean } {
  const p = placeOf(code.trim())
  if (!p) return { groups, added: false }
  const at = groups.findIndex((g) => g.tag === p.tag)
  const g = at < 0 ? { tag: p.tag, n: p.n, codes: Array<string | undefined>(p.n).fill(undefined) } : groups[at]
  if (g.n !== p.n || g.codes[p.i - 1] !== undefined) return { groups, added: false }
  const codes = g.codes.slice()
  codes[p.i - 1] = code.trim()
  const next = { ...g, codes }
  return { groups: at < 0 ? [...groups, next] : groups.map((x, k) => (k === at ? next : x)), added: true }
}

export const complete = (g: Group) => g.codes.every((c) => c !== undefined)

export const scannedCount = (g: Group) => g.codes.filter((c) => c !== undefined).length

/** The entries to send: only complete groups, each its codes in order. */
export const entriesOf = (groups: Group[]): string[][] => groups.filter(complete).map((g) => g.codes as string[])
