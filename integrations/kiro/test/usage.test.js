import assert from 'node:assert/strict'
import { test } from 'node:test'
import { usageReport } from '../lib/usage.js'

const NOW = new Date('2026-12-11T12:00:00.000Z')

const sample = () => ({
  planName: 'KIRO PRO', billingCycleReset: '2027-01-01',
  overagesEnabled: false, isEnterprise: false,
  usageBreakdowns: [{
    resourceType: 'CREDIT', displayName: 'Credits', used: 250, limit: 1000, percentage: 25,
    currentOverages: 0, overageRate: 0.04, overageCharges: 0, currency: 'USD', hasLimit: true,
  }],
  bonusCredits: [
    { name: 'Promotional bonus credits for testing', used: 0, total: 2000, daysUntilExpiry: 30 },
    { name: 'Trial credits', used: 0, total: 500, daysUntilExpiry: 120, bonusType: 'FIRST_UPGRADE_TRIAL' },
  ],
  addOnCredits: [], overageCapable: true,
})

test('usageReport turns the Kiro usage data into three stable windows', () => {
  const report = usageReport(sample(), NOW)
  assert.equal(report.provider, 'kiro')
  assert.equal(report.name, 'KIRO PRO')
  assert.equal(report.plan, 'KIRO PRO')
  assert.equal(report.sampled_at, '2026-12-11T12:00:00.000Z')
  assert.deepEqual(report.windows, [
    { label: 'Monthly 1000', window_minutes: 44_640, used_percent: 25, resets_at: '2027-01-01T00:00:00.000Z' },
    // The SDK caps labels at 32 bytes; the value survives and the long name is clipped.
    { label: 'Promotional bonus credits f 2000', window_minutes: 43200, used_percent: 0, resets_at: '2027-01-10T00:00:00.000Z' },
    { label: 'Trial credits 500', window_minutes: 172800, used_percent: 0, resets_at: '2027-04-10T00:00:00.000Z' },
  ])
})

test('usageReport skips invalid entries and derives or clamps percentages', () => {
  const data = sample()
  data.usageBreakdowns = [
    { hasLimit: false, limit: 1000, used: 10 },
    { hasLimit: true, limit: 0, used: 10 },
    { hasLimit: true, limit: 40, used: 10 },
    { hasLimit: true, limit: 40, used: 60 },
  ]
  data.bonusCredits = [
    { name: 'Already used up', used: 0, total: 0, daysUntilExpiry: 10 },
    { name: 'No expiry', used: 0, total: 100, daysUntilExpiry: undefined },
  ]
  data.addOnCredits = [{ name: 'Add-on', used: 50, total: 200, daysUntilExpiry: 0 }]
  const report = usageReport(data, NOW)
  assert.deepEqual(report.windows.map((window) => [window.label, window.used_percent, window.window_minutes]), [
    ['Monthly 40', 25, 44_640],
    ['Add-on 200', 25, 1_440],
  ])
  assert.equal(report.windows.every((window) => window.used_percent >= 0 && window.used_percent <= 100), true)
  // The billing cycle reset comes from the report, not from each breakdown entry.
  data.billingCycleReset = 'not-a-date'
  assert.deepEqual(usageReport(data, NOW).windows.map((window) => window.label), ['Add-on 200'])
})

test('usageReport returns null when there is no usable data and never exceeds 32 windows', () => {
  assert.equal(usageReport(undefined, NOW), null)
  assert.equal(usageReport('nope', NOW), null)
  const data = sample()
  data.usageBreakdowns = Array.from({ length: 40 }, (_, index) => ({
    hasLimit: true, limit: 1000 + index, used: 0, billingCycleReset: '2027-01-01',
  }))
  data.bonusCredits = []
  assert.equal(usageReport(data, NOW).windows.length, 32)
})

test('usageReport merges allowances by expiry day and keeps different days apart', () => {
  const data = sample()
  data.usageBreakdowns = [{ hasLimit: true, limit: 1000, used: 100, percentage: 10 }]
  data.bonusCredits = [
    { name: 'First bonus', used: 100, total: 2000, daysUntilExpiry: 30 },
    { name: 'Second bonus', used: 300, total: 2000, daysUntilExpiry: 30.9 },
    { name: 'Trial credits', used: 0, total: 500, daysUntilExpiry: 120 },
  ]
  data.addOnCredits = [{ name: 'Add-on', used: 150, total: 1500, daysUntilExpiry: 30 }]
  const report = usageReport(data, NOW)
  assert.deepEqual(report.windows, [
    { label: 'Monthly 1000', window_minutes: 44_640, used_percent: 10, resets_at: '2027-01-01T00:00:00.000Z' },
    { label: 'Bonus 5500', window_minutes: 43_200, used_percent: 10, resets_at: '2027-01-10T00:00:00.000Z' },
    { label: 'Trial credits 500', window_minutes: 172_800, used_percent: 0, resets_at: '2027-04-10T00:00:00.000Z' },
  ])
  assert.equal(report.windows.every((window) => Buffer.byteLength(window.label) <= 32), true)
})

test('usageReport groups fractional expiry days by their clamped window length', () => {
  const data = sample()
  data.usageBreakdowns = [{ hasLimit: true, limit: 1000, used: 100, percentage: 10 }]
  data.bonusCredits = [
    { name: 'Short bonus', used: 100, total: 1000, daysUntilExpiry: 0.4 },
    { name: 'Next-day bonus', used: 50, total: 500, daysUntilExpiry: 1.5 },
  ]
  data.addOnCredits = []
  const report = usageReport(data, NOW)
  assert.deepEqual(report.windows, [
    { label: 'Monthly 1000', window_minutes: 44_640, used_percent: 10, resets_at: '2027-01-01T00:00:00.000Z' },
    { label: 'Bonus 1500', window_minutes: 1_440, used_percent: 10, resets_at: '2026-12-12T00:00:00.000Z' },
  ])
})

test('usageReport skips allowances that have already expired', () => {
  const data = sample()
  data.bonusCredits = [
    { name: 'Fractional expired bonus', used: 0, total: 1000, daysUntilExpiry: -0.1 },
    { name: 'Whole expired bonus', used: 0, total: 1000, daysUntilExpiry: -1 },
  ]
  data.addOnCredits = []
  assert.deepEqual(usageReport(data, NOW).windows.map((window) => window.label), ['Monthly 1000'])
})

test('usageReport clamps each allowance before merging its group', () => {
  const data = sample()
  data.usageBreakdowns = []
  data.bonusCredits = [
    { name: 'Over-used bonus', used: 5000, total: 1000, daysUntilExpiry: 10 },
    { name: 'Negative-used bonus', used: -400, total: 1000, daysUntilExpiry: 10.5 },
    { name: 'Normal bonus', used: 500, total: 1000, daysUntilExpiry: 10.9 },
  ]
  data.addOnCredits = []
  assert.deepEqual(usageReport(data, NOW).windows, [
    { label: 'Bonus 3000', window_minutes: 14_400, used_percent: 50, resets_at: '2026-12-21T00:00:00.000Z' },
  ])
})

test('usageReport hides a full monthly window while an allowance is unused', () => {
  const data = sample()
  data.usageBreakdowns = [{ hasLimit: true, limit: 1000, used: 1000 }]
  data.bonusCredits = [
    { name: 'Used bonus', used: 1000, total: 1000, daysUntilExpiry: 10 },
    { name: 'Open bonus', used: 0, total: 500, daysUntilExpiry: 20 },
  ]
  data.addOnCredits = []
  assert.deepEqual(usageReport(data, NOW).windows.map((window) => window.label), ['Used bonus 1000', 'Open bonus 500'])

  data.bonusCredits[1].used = 500
  const report = usageReport(data, NOW)
  assert.deepEqual(report.windows.map((window) => [window.label, window.used_percent]), [
    ['Monthly 1000', 100],
    ['Used bonus 1000', 100],
    ['Open bonus 500', 100],
  ])

  data.bonusCredits[1].used = 0
  data.usageBreakdowns[0].used = 900
  assert.deepEqual(usageReport(data, NOW).windows.map((window) => window.label), [
    'Monthly 1000', 'Used bonus 1000', 'Open bonus 500',
  ])
})
