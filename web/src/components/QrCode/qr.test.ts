import jsQR from 'jsqr'
import { encode } from 'uqr'
import { describe, expect, it } from 'vitest'

// #46: a code as printed (version 25, 1,800 characters of base45 at the
// lowest error correction) is read back exactly, as the scan screen reads it.
const piece = 'HP:0A1B2C:1/4:' + '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ $%*+-./:'.repeat(40).slice(0, 1800)

function pixels(text: string, scale: number) {
  const { data, size } = encode(text, { ecc: 'L', border: 4 })
  const w = size * scale
  const img = new Uint8ClampedArray(w * w * 4)
  for (let y = 0; y < w; y++)
    for (let x = 0; x < w; x++) {
      const v = data[Math.floor(y / scale)][Math.floor(x / scale)] ? 0 : 255
      img.set([v, v, v, 255], (y * w + x) * 4)
    }
  return { img, w, size }
}

describe('QR code (#46)', () => {
  it('a printed piece is read back exactly', () => {
    const { img, w, size } = pixels(piece, 3)
    expect(size).toBeLessThanOrEqual(117 + 8) // version 25 and its quiet zone
    expect(jsQR(img, w, w)?.data).toBe(piece)
  })
})
