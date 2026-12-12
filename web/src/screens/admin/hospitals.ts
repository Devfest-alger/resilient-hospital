// Helpers of the new-hospital screen (#182). The gateway checks everything;
// these only help reading and typing.

// As the gateway accepts a name: cmd/hospital/invite.go validName.
export const HOSPITAL_NAME = /^[A-Za-z0-9-]{1,64}$/

// "8e0ed4b9…" → "8e0e d4b9 …": read aloud in groups of four.
export function groupFingerprint(fp: string): string {
  return fp.replace(/(.{4})(?=.)/g, '$1 ')
}

// How many characters, read by phone by the new hospital, the administrator
// types before approving.
export const SPOKEN = 8

// The administrator typed the start of the fingerprint the new hospital read
// to them by phone: spaces and case ignored, at least SPOKEN characters, and
// the same as the request's. This is what ties the request on the screen to
// the hospital on the phone.
export function matchesSpoken(fingerprint: string, typed: string): boolean {
  const t = typed.replace(/\s+/g, '').toLowerCase()
  return t.length >= SPOKEN && fingerprint.toLowerCase().startsWith(t)
}

// Minutes left before an invitation expires, never below zero.
export function minutesLeft(expires: number, now: Date): number {
  return Math.max(0, Math.ceil((expires * 1000 - now.getTime()) / 60000))
}
