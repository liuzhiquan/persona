// Kiro reports subscription limits through `_kiro.dev/commands/execute` ({command:'usage'}).
// Only the command's `data` is used: `message` may name the signed-in account.

const MAX_WINDOWS = 32
const MAX_LABEL = 32
const DAY_MS = 24 * 60 * 60 * 1000

const finite = (value) => typeof value === 'number' && Number.isFinite(value)
const clamp = (value) => Math.min(100, Math.max(0, value))

function clip(text, maxBytes) {
  let out = ''
  for (const character of text) {
    if (Buffer.byteLength(out + character) > maxBytes) break
    out += character
  }
  return out
}

// The SDK allows at most 32 bytes per window label. Keep the trailing value and clip the
// plan or bonus name instead of dropping a real window.
function fitLabel(name, suffix) {
  const full = `${name} ${suffix}`
  if (Buffer.byteLength(full) <= MAX_LABEL) return full
  const room = MAX_LABEL - Buffer.byteLength(` ${suffix}`)
  if (room <= 0) return undefined
  const clipped = clip(name, room)
  return clipped ? `${clipped} ${suffix}` : undefined
}

// A date-only value ("2027-01-01") names midnight UTC.
function resetDay(value) {
  if (typeof value !== 'string') return undefined
  const match = /^(\d{4})-(\d{2})-(\d{2})/.exec(value.trim())
  if (!match) return undefined
  const year = Number(match[1])
  const month = Number(match[2])
  const day = Number(match[3])
  const ms = Date.UTC(year, month - 1, day)
  const parsed = new Date(ms)
  // Reject dates that Date.UTC normalized into another day or month.
  if (parsed.getUTCFullYear() !== year || parsed.getUTCMonth() !== month - 1 || parsed.getUTCDate() !== day) {
    return undefined
  }
  return ms
}

function monthly(entry, cycleReset) {
  if (!entry || entry.hasLimit !== true || !finite(entry.limit) || entry.limit <= 0) return undefined
  const label = fitLabel('Monthly', String(entry.limit))
  const resetAt = resetDay(cycleReset)
  if (!label || resetAt === undefined) return undefined
  let used = entry.percentage
  if (!finite(used)) used = finite(entry.used) ? (entry.used / entry.limit) * 100 : NaN
  if (!finite(used)) return undefined
  const reset = new Date(resetAt)
  const previous = Date.UTC(reset.getUTCFullYear(), reset.getUTCMonth() - 1, reset.getUTCDate())
  const minutes = Math.round((resetAt - previous) / 60_000)
  if (!Number.isSafeInteger(minutes) || minutes <= 0) return undefined
  return { label, window_minutes: minutes, used_percent: clamp(used), resets_at: reset.toISOString() }
}

// Kiro may grant several bonuses that expire on the same day; the hub deduplicates windows by
// length, so entries sharing a window length become one window with their totals added.
// Entries group by the clamped day count that also sets window_minutes: a negative
// daysUntilExpiry has already expired and is skipped, while 0..1 day and 1..2 days both fall
// into the same 1-day (1440 minute) window. Each entry's used amount is clamped to
// [0, total] before summing so one malformed entry cannot skew the group's percentage.
function allowances(data, now) {
  const groups = new Map()
  for (const key of ['bonusCredits', 'addOnCredits']) {
    for (const entry of Array.isArray(data[key]) ? data[key] : []) {
      if (!entry || typeof entry.name !== 'string' || !entry.name.trim()) continue
      if (!finite(entry.total) || entry.total <= 0 || !finite(entry.used) || !finite(entry.daysUntilExpiry)) continue
      if (entry.daysUntilExpiry < 0) continue
      const days = Math.max(1, Math.floor(entry.daysUntilExpiry))
      const minutes = days * 1_440
      if (!Number.isSafeInteger(minutes)) continue
      const start = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate())
      const reset = new Date(start + days * DAY_MS)
      if (!Number.isFinite(reset.getTime())) continue
      const used = Math.min(entry.total, Math.max(0, entry.used))
      const group = groups.get(days)
      if (group) {
        group.used += used
        group.total += entry.total
        group.count++
      } else {
        groups.set(days, { name: entry.name.trim(), minutes, reset, used, total: entry.total, count: 1 })
      }
    }
  }
  const windows = []
  for (const group of groups.values()) {
    const label = fitLabel(group.count > 1 ? 'Bonus' : group.name, String(group.total))
    if (!label) continue
    windows.push({
      label, window_minutes: group.minutes,
      used_percent: clamp((group.used / group.total) * 100), resets_at: group.reset.toISOString(),
    })
  }
  return windows
}

/**
 * Turns one `_kiro.dev/commands/execute` usage response's `data` into an `rt.usageWindows`
 * report. Invalid entries are skipped; null means there is nothing to report.
 */
export function usageReport(data, now = new Date()) {
  if (!data || typeof data !== 'object' || Array.isArray(data)) return null
  const at = now instanceof Date ? now : new Date(now)
  if (!Number.isFinite(at.getTime())) return null
  const planName = typeof data.planName === 'string' ? data.planName.trim() : ''
  const plan = planName && Buffer.byteLength(planName) <= 128 ? planName : undefined
  const windows = []
  const add = (window) => {
    if (window && windows.length < MAX_WINDOWS) windows.push(window)
    return windows.length >= MAX_WINDOWS
  }
  const monthlyWindows = []
  for (const entry of Array.isArray(data.usageBreakdowns) ? data.usageBreakdowns : []) {
    const window = monthly(entry, data.billingCycleReset)
    if (window) monthlyWindows.push(window)
  }
  const allowanceWindows = allowances(data, at)
  // A full monthly window would hide the allowances the account can still spend.
  const hasUnusedAllowance = allowanceWindows.some((window) => window.used_percent < 100)
  for (const window of monthlyWindows) {
    if (hasUnusedAllowance && window.used_percent >= 100) continue
    if (add(window)) break
  }
  if (windows.length < MAX_WINDOWS) {
    for (const window of allowanceWindows) {
      if (add(window)) break
    }
  }
  return {
    provider: 'kiro', name: plan || 'Kiro', ...(plan ? { plan } : {}),
    sampled_at: at.toISOString(), windows,
  }
}
