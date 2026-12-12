// Wraps text written in the other direction (a Latin name, "AB+", a staff
// number) so it keeps its own order inside a sentence of either language:
// Unicode first-strong isolate, then pop directional isolate.
export const isolate = (text: string): string => (text ? `\u2068${text}\u2069` : text)
