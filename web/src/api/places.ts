import { call } from './client'
import type {
  Bed,
  BedOverview,
  BedState,
  CorrectionIn,
  Decision,
  Department,
  MoveIn,
  Room,
  StockLine,
  StockView,
  Stay,
  StayIn,
} from './types'

// Beds, rooms, stays and stock: where patients and medicines are.

export const getBeds = (): Promise<BedOverview> => call<BedOverview>('GET', '/api/beds')

export const addBed = (department: Department, label: string): Promise<Bed> =>
  call<Bed>('POST', '/api/beds', { department, label })

export const assignBed = (bed: string, stay: string): Promise<Bed> =>
  call<Bed>('POST', `/api/beds/${encodeURIComponent(bed)}/assign`, { stay })

// A used bed only accepts `to_clean`, which releases it.
export const setBedState = (bed: string, state: Exclude<BedState, 'used'>): Promise<Bed> =>
  call<Bed>('POST', `/api/beds/${encodeURIComponent(bed)}/state`, { state })

export const getRooms = (department: Department): Promise<Room[]> =>
  call<Room[]>('GET', `/api/rooms?department=${department}`)

export const addRoom = (department: Department, label: string): Promise<Room> =>
  call<Room>('POST', '/api/rooms', { department, label })

export const cleanRoom = (department: Department, label: string): Promise<Room> =>
  call<Room>('POST', `/api/rooms/${encodeURIComponent(label)}/clean`, { department })

export const getStays = (department: Department): Promise<Stay[]> =>
  call<Stay[]>('GET', `/api/stays?department=${department}`)

export const openStay = (stay: StayIn): Promise<Stay> => call<Stay>('POST', '/api/stays', stay)

// 409 `decide`: ApiError.data lists the open requests that still need a decision.
export const discharge = (stay: string, decisions: Record<string, Decision> = {}): Promise<Stay> =>
  call<Stay>('POST', `/api/stays/${encodeURIComponent(stay)}/discharge`, { decisions })

export const getStock = (location: Department): Promise<StockView> =>
  call<StockView>('GET', `/api/stock?location=${location}`)

// A delivery in is a correction with a positive delta.
export const correctStock = (correction: CorrectionIn): Promise<StockLine> =>
  call<StockLine>('POST', '/api/stock/corrections', correction)

export const moveStock = (move: MoveIn): Promise<StockLine[]> => call<StockLine[]>('POST', '/api/stock/moves', move)
