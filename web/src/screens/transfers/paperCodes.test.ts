import { describe, expect, it } from 'vitest'
import { addCode, complete, entriesOf, placeOf, scannedCount, type Group } from './paperCodes'

const code = (tag: string, i: number, n: number) => `HP:${tag}:${i}/${n}:PIECE${i}`

describe('paper codes (#46)', () => {
  it('reads a place', () => {
    expect(placeOf(code('0A1B2C', 2, 4))).toEqual({ tag: '0A1B2C', i: 2, n: 4 })
    for (const bad of ['H1:ABC', 'HP:0a1b2c:1/2:X', 'HP:0A1B2C:3/2:X', 'HP:0A1B2C:0/2:X', 'HP:0A1B2C:1/2:', 'hello']) {
      expect(placeOf(bad)).toBeNull()
    }
  })

  it('groups two entries scanned in any order', () => {
    let groups: Group[] = []
    for (const c of [code('AAAAAA', 2, 2), code('BBBBBB', 3, 3), code('AAAAAA', 1, 2), code('BBBBBB', 1, 3)]) {
      groups = addCode(groups, c).groups
    }
    expect(groups.map((g) => [g.tag, scannedCount(g), complete(g)])).toEqual([
      ['AAAAAA', 2, true],
      ['BBBBBB', 2, false],
    ])
    expect(entriesOf(groups)).toEqual([[code('AAAAAA', 1, 2), code('AAAAAA', 2, 2)]])
  })

  it('ignores a code twice, another count, or not ours', () => {
    let groups = addCode([], code('AAAAAA', 1, 2)).groups
    expect(addCode(groups, code('AAAAAA', 1, 2)).added).toBe(false)
    expect(addCode(groups, code('AAAAAA', 2, 3)).added).toBe(false)
    expect(addCode(groups, 'https://example.invalid').added).toBe(false)
    groups = addCode(groups, ` ${code('AAAAAA', 2, 2)}\n`).groups
    expect(entriesOf(groups)[0][1]).toBe(code('AAAAAA', 2, 2))
  })
})
