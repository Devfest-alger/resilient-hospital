import { describe, expect, it } from 'vitest'
import storeGo from '../../../../internal/store/store.go?raw'
import * as read from './read'
import { seed, source } from './seed'
import type { Tables } from './tables'

// The columns of every table, as the node's migrations create them.
function columnsFromGo(): Record<string, string[]> {
  const tables: Record<string, string[]> = {}
  for (const [, name, body] of storeGo.matchAll(/CREATE TABLE (\w+) \(([\s\S]*?)\n\) STRICT;/g)) {
    tables[name] = body
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line && !line.startsWith('--') && !/^(PRIMARY KEY|CHECK|UNIQUE)/.test(line))
      .map((line) => line.split(/\s+/)[0].replaceAll('"', ''))
  }
  for (const [, name, column] of storeGo.matchAll(/ALTER TABLE (\w+) ADD COLUMN (\w+)/g)) tables[name].push(column)
  return tables
}

const here = (department: string, now = new Date()): read.Here => ({
  departments: [department as read.Here['departments'][number]],
  source: source(department),
  now,
})

describe('the mock rows are node.db rows', () => {
  const go = columnsFromGo()
  const db = seed()

  it('knows every table of the node', () => {
    expect(Object.keys(db).sort()).toEqual(Object.keys(go).sort())
  })

  for (const [table, rows] of Object.entries(db) as [keyof Tables, object[]][]) {
    it(`${table} rows have exactly its columns`, () => {
      for (const row of rows) expect(Object.keys(row).sort()).toEqual([...go[table]].sort())
    })
  }

  it('stores flags as 0 or 1 and "not set" as an empty string, never null', () => {
    for (const rows of Object.values(db) as object[][]) {
      for (const row of rows) {
        for (const value of Object.values(row)) {
          expect(value).not.toBeNull()
          expect(value).not.toBeUndefined()
        }
      }
    }
    for (const p of db.patients) expect([0, 1]).toContain(p.confirmed)
    for (const r of db.requests) expect([0, 1]).toContain(r.cancel_asked)
  })

  it('uses the node\'s id formats', () => {
    for (const p of db.patients) expect(p.id).toMatch(/^P[0-9A-HJKMNP-TV-Z]{26}$/)
    for (const r of db.requests) expect(r.id).toMatch(/^R[0-9A-HJKMNP-TV-Z]{26}$/)
    for (const s of db.stays) expect(s.id).toMatch(/^S[0-9A-HJKMNP-TV-Z]{26}$/)
    for (const b of db.beds) expect(b.id).toBe(`${b.department}-${b.label}`)
  })

  it('holds no real-looking national number', () => {
    for (const p of db.patients) if (p.nin) expect(p.nin).toMatch(/^000000\d{12}$/)
  })
})

describe('answers are built as the node builds them', () => {
  it('normalizes names as patients.go does', () => {
    expect(read.normalize('  Imane   Chérif ')).toBe('imane cherif')
    expect(read.normalize('أمينة')).toBe('امينه')
    expect(read.normalize('Ben-Ali')).toBe('ben ali')
  })

  it('leaves empty patient fields out, as omitempty does', () => {
    const db = seed()
    const row = db.patients.find((p) => p.name_ar === '')!
    const p = read.toPatient(row)
    expect('name_ar' in p).toBe(false)
    expect(p.identity_confirmed).toBe(row.confirmed === 1)
  })

  it('finds the same woman registered twice', () => {
    const db = seed()
    const provisional = db.patients.find((p) => p.confirmed === 0)!
    expect(read.detail(db, provisional.id)!.possible_duplicates).toHaveLength(1)
    expect(read.search(db, 'imane').every((p) => p.possible_duplicate)).toBe(true)
  })

  it('works out "received" and "call them" from the acks', () => {
    const db = seed()
    const out = read.box(db, here('maternity'), 'maternity', 'out')
    const urgent = out.find((r) => r.kind === 'medicine' && r.priority === 'urgent')!
    expect(urgent.received).toBe(false)
    expect(urgent.call_them).toBe(true)
    expect(urgent.message).toBe('Not received. Call them.')
    expect(urgent.allergies).toEqual({ status: 'known', items: ['Pénicilline'] })
    const lab = out.find((r) => r.kind === 'lab' && r.state === 'requested')!
    expect(lab.received).toBe(true)
    // In the pharmacy's own work list, it is here: received.
    const inbox = read.box(db, here('pharmacy'), 'pharmacy', 'in')
    expect(inbox.find((r) => r.id === urgent.id)!.received).toBe(true)
  })

  it('sorts the work list urgent first, then oldest', () => {
    const db = seed()
    const inbox = read.box(db, here('laboratory'), 'laboratory', 'in')
    expect(inbox.every((r) => ['requested', 'accepted', 'in_progress'].includes(r.state))).toBe(true)
    const times = inbox.filter((r) => r.priority === 'normal').map((r) => r.created_at)
    expect(times).toEqual([...times].sort())
  })

  it('counts stock from its moves', () => {
    const db = seed()
    const pharmacy = read.stockView(db, here('pharmacy', new Date('2026-12-11T12:00:00Z')), 'pharmacy')
    const qty = (batch: string) => pharmacy.lines.find((l) => l.batch === batch)?.quantity
    expect(qty('OX-2703')).toBe(40) // 50 delivered, 10 to the maternity
    expect(qty('PA-2801')).toBe(297) // 320 delivered, 20 to the maternity, 3 to a patient
    expect(pharmacy.lines.find((l) => l.batch === 'OX-2611')!.expired).toBe(true)
    expect(pharmacy.used).toEqual([{ medicine: 'paracetamol-1g', used: 3 }])
    const maternity = read.stockView(db, here('maternity'), 'maternity')
    expect(maternity.lines.find((l) => l.batch === 'OX-2703')!.quantity).toBe(4)
    expect(maternity.used).toEqual([{ medicine: 'oxytocin-5iu', used: 6 }])
  })

  it('works out room states from requests and cleanings', () => {
    const db = seed()
    const rooms = read.rooms(db, here('surgery'), 'surgery')
    expect(rooms.map((r) => [r.label, r.state])).toEqual([
      ['bloc-1', 'reserved'],
      ['bloc-2', 'to_clean'],
    ])
    db.room_cleanings.push({ id: 'C', department: 'surgery', label: 'bloc-2', at: new Date().toISOString().slice(0, 19) + 'Z', by: 'staff-052' })
    expect(read.room(db, here('surgery'), 'surgery', 'bloc-2').state).toBe('free')
  })

  it('reads the allergies of the last arrival into the care view', () => {
    const db = seed()
    const amina = db.patients.find((p) => p.name_fr === 'Amina Belkacem')!
    const care = read.careView(db, amina.id)
    expect(care.allergies.status).toBe('known')
    expect(care.allergies.by).toBe('staff-017')
    expect(care.entries.map((e) => e.type)).toEqual(['care.vitals', 'care.medicine_given'])
    expect(care.entries[0].arrival!.reason).toContain('38 SA')
  })
})
