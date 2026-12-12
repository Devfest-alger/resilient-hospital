import { call } from './client'

// The paper record (#46): the codes printed on form n°03, and the scanned
// codes read and submitted at the receiving hospital. Shapes as
// internal/transfer/paper.go sends them.

export interface Printed {
  what: 'access_grant' | 'transfer'
  codes: string[]
}

export interface PaperView {
  entry_id: string
  file_id: string
  type: string
  signed_by: string
  author: string
  created_at: number
  receivers: string[]
  readable: boolean
  text?: string
  patient?: { name_fr?: string; name_ar?: string; sex?: string; birth_year?: number }
  keys?: number
  here: 'new' | 'waiting' | 'agreed'
  result?: { entry_id: string; answer: string; reason?: string }
}

export const getPaper = (id: string): Promise<Printed[]> => call<Printed[]>('GET', `/api/transfers/out/${encodeURIComponent(id)}/paper`)
export const readPaper = (entries: string[][]): Promise<PaperView[]> => call<PaperView[]>('POST', '/api/paper/read', { entries })
export const submitPaper = (entries: string[][]): Promise<PaperView[]> => call<PaperView[]>('POST', '/api/paper/submit', { entries })
