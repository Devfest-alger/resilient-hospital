// What the map shows in each scene, in the order of TEXT.scenes. A scene is
// plain data: which machines are down, which links are cut, what travels on
// which link, and the labels next to the machines. The same shape could later
// be fed by the simulator's event stream (#121).

export type NodeId = 'mat' | 'pha' | 'lab' | 'gw' | 'b' | 'c'
export type LinkId = 'mat-pha' | 'mat-lab' | 'mat-gw' | 'a-b' | 'a-c' | 'b-c'

// The state shapes of the screens (web/src/assets/glyphs).
export type Glyph = 'queued' | 'delivered' | 'accepted' | 'admitted' | 'failed' | 'declined' | 'draft'

export type TagKey =
  | 'tagRequested'
  | 'tagDelivered'
  | 'tagResult'
  | 'tagNotReceived'
  | 'tagCatchUp'
  | 'tagStored'
  | 'tagAlone'
  | 'tagCourier'
  | 'tagPaper'

export interface Flow {
  link: LinkId
  back?: boolean // from the second end to the first
  kind: 'request' | 'answer' | 'entry'
  delay?: number // seconds, so two flows on one scene do not overlap
}

export interface Scene {
  focus: 'all' | 'a' | 'between'
  down: NodeId[]
  cut: LinkId[]
  flows: Flow[]
  tags: Partial<Record<NodeId, { glyph: Glyph; text: TagKey }>>
  banner: 'pharmacy' | 'hospitals' | 'back' | null
  outbox: number | null // messages waiting in A's outbox; null: not shown
  agreement: { a: boolean; b: boolean; c: boolean; state: 'local' | 'waiting' | 'agreed' } | null
  counters: boolean // "lost 0, duplicates 0"
  courier: boolean
}

const calm: Scene = {
  focus: 'all',
  down: [],
  cut: [],
  flows: [],
  tags: {},
  banner: null,
  outbox: null,
  agreement: null,
  counters: false,
  courier: false,
}

export const SCENES: Scene[] = [
  // Title
  { ...calm },
  // 01 Inside hospital A: each department on its own machine
  { ...calm, focus: 'a' },
  // 02 A normal day: maternity asks the pharmacy and the laboratory
  {
    ...calm,
    focus: 'a',
    flows: [
      { link: 'mat-pha', kind: 'request' },
      { link: 'mat-pha', back: true, kind: 'answer', delay: 0.8 },
      { link: 'mat-lab', kind: 'request', delay: 0.4 },
      { link: 'mat-lab', back: true, kind: 'answer', delay: 1.2 },
    ],
    tags: {
      pha: { glyph: 'admitted', text: 'tagDelivered' },
      lab: { glyph: 'admitted', text: 'tagResult' },
    },
  },
  // 03 Between hospitals, over the internet: agreed at 2 of 3
  {
    ...calm,
    focus: 'between',
    flows: [
      { link: 'mat-gw', kind: 'entry' },
      { link: 'a-b', kind: 'entry', delay: 0.6 },
      { link: 'a-c', kind: 'entry', delay: 0.6 },
    ],
    tags: {
      b: { glyph: 'accepted', text: 'tagStored' },
      c: { glyph: 'accepted', text: 'tagStored' },
    },
    agreement: { a: true, b: true, c: true, state: 'agreed' },
  },
  // 04 The pharmacy goes down: maternity goes on, its request waits
  {
    ...calm,
    focus: 'a',
    down: ['pha'],
    cut: ['mat-pha'],
    flows: [
      { link: 'mat-lab', kind: 'request' },
      { link: 'mat-lab', back: true, kind: 'answer', delay: 0.8 },
    ],
    tags: {
      mat: { glyph: 'failed', text: 'tagNotReceived' },
      lab: { glyph: 'admitted', text: 'tagResult' },
    },
    banner: 'pharmacy',
  },
  // 05 The pharmacy is back: it catches up by itself
  {
    ...calm,
    focus: 'a',
    flows: [
      { link: 'mat-pha', back: true, kind: 'request' },
      { link: 'mat-pha', kind: 'answer', delay: 0.7 },
    ],
    tags: {
      pha: { glyph: 'delivered', text: 'tagCatchUp' },
    },
    banner: 'back',
    counters: true,
  },
  // 06 The internet is cut: A works alone, its messages wait. Nothing is
  // faded: inside A everything goes on.
  {
    ...calm,
    focus: 'all',
    cut: ['a-b', 'a-c'],
    flows: [
      { link: 'mat-pha', kind: 'request' },
      { link: 'mat-lab', kind: 'request', delay: 0.6 },
      { link: 'b-c', kind: 'entry', delay: 0.3 },
      { link: 'b-c', back: true, kind: 'entry', delay: 1.1 },
    ],
    tags: {
      gw: { glyph: 'queued', text: 'tagAlone' },
    },
    banner: 'hospitals',
    outbox: 3,
    agreement: { a: true, b: false, c: false, state: 'waiting' },
  },
  // 07 The internet is back: each message arrives once
  {
    ...calm,
    focus: 'between',
    flows: [
      { link: 'a-b', kind: 'entry' },
      { link: 'a-c', kind: 'entry', delay: 0.4 },
    ],
    tags: {
      b: { glyph: 'accepted', text: 'tagStored' },
      c: { glyph: 'accepted', text: 'tagStored' },
    },
    banner: 'back',
    outbox: 0,
    agreement: { a: true, b: true, c: true, state: 'agreed' },
    counters: true,
  },
  // 08 A long cut: a USB key, or a sheet of paper
  {
    ...calm,
    focus: 'between',
    cut: ['a-b', 'a-c'],
    tags: {
      gw: { glyph: 'queued', text: 'tagCourier' },
      b: { glyph: 'delivered', text: 'tagPaper' },
    },
    banner: 'hospitals',
    outbox: 3,
    courier: true,
  },
  // Summary
  { ...calm, counters: true, agreement: { a: true, b: true, c: true, state: 'agreed' } },
]
