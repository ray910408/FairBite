import type {
  CandidateRow, DrawRow, LocationVoteRow, MemberRow, Room, ShortlistPickRow, ShortlistVoteRow, VoteRow,
} from './types'

export type RoomSnapshot = {
  room: Room
  members: MemberRow[]
  candidates: CandidateRow[]
  draw: DrawRow | null
  votes: VoteRow[]
  locationVotes: LocationVoteRow[]
  shortlistVotes: ShortlistVoteRow[]
  shortlistPicks: ShortlistPickRow[]
}

// PostgREST 只知道 jsonb 是 Json。先驗證畫面迭代的集合、關聯資料與版本，
// 格式錯誤走載入失敗流程，保留上一份可用的快照。
function record(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function rows(value: unknown): value is Record<string, unknown>[] {
  return Array.isArray(value) && value.every(record)
}

function version(value: unknown) {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}

function validRoom(room: unknown, id: string) {
  return record(room) && room.id === id && typeof room.host_id === 'string' && typeof room.code === 'string' &&
    version(room.search_version) && version(room.draw_version) && typeof room.status === 'string' &&
    ['lobby', 'candidates', 'shortlisting', 'voting', 'relocating', 'pending', 'decided'].includes(room.status)
}

function validDraw(draw: unknown, id: string) {
  return draw === null || (record(draw) && draw.room_id === id && version(draw.version) &&
    typeof draw.winner_restaurant_id === 'string' && record(draw.probabilities))
}

function validVotes(data: Record<string, unknown>, id: string) {
  const byMember = (row: Record<string, unknown>) => row.room_id === id && typeof row.user_id === 'string'
  const forRestaurant = (row: Record<string, unknown>) => byMember(row) && typeof row.restaurant_id === 'string'
  return rows(data.votes) && data.votes.every(v => forRestaurant(v) && (v.kind === 'up' || v.kind === 'veto')) &&
    rows(data.locationVotes) && data.locationVotes.every(byMember) &&
    rows(data.shortlistVotes) && data.shortlistVotes.every(byMember) &&
    rows(data.shortlistPicks) && data.shortlistPicks.every(forRestaurant)
}

function validCandidate(c: Record<string, unknown>, id: string) {
  return c.room_id === id && typeof c.restaurant_id === 'string' && (c.status === 'kept' || c.status === 'excluded') &&
    (c.probability === null || typeof c.probability === 'number') && record(c.restaurants) &&
    typeof c.restaurants.name === 'string' && Array.isArray(c.exclusion_kinds) &&
    rows(c.weight_breakdown) && c.weight_breakdown.every(t => typeof t.factor === 'string' &&
      typeof t.mult === 'number' && typeof t.reason === 'string')
}

export function isRoomSnapshot(data: unknown, id: string): data is RoomSnapshot {
  if (!record(data) || !validRoom(data.room, id)) return false
  const { members, candidates, draw } = data
  if (!rows(members) || !members.every(m => m.room_id === id && typeof m.user_id === 'string' &&
    Array.isArray(m.cuisines) && Array.isArray(m.dietary))) return false
  return rows(candidates) && candidates.every(c => validCandidate(c, id)) && validDraw(draw, id) && validVotes(data, id)
}
