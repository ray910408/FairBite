/// <reference types="node" />
import { readFileSync, readdirSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const SRC_ROOT = fileURLToPath(new URL('..', import.meta.url))
const MAX_SOURCE_FILE_LINES = 350

const FORBIDDEN_PATTERNS: Array<{ label: string; pattern: RegExp }> = [
  { label: 'eslint-disable directive', pattern: /\beslint-disable\b/ },
  { label: 'oxlint-disable directive', pattern: /\boxlint-disable\b/ },
  { label: '@ts-ignore directive', pattern: /@ts-ignore\b/ },
  { label: '@ts-expect-error directive', pattern: /@ts-expect-error\b/ },
  { label: '@ts-nocheck directive', pattern: /@ts-nocheck\b/ },
  { label: 'as any type escape hatch', pattern: /\bas\s+any\b/ },
]

function collectProductionSourceFiles(dir: string): string[] {
  const results: string[] = []
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name)
    if (entry.isDirectory()) {
      if (entry.name === 'test') continue
      results.push(...collectProductionSourceFiles(full))
      continue
    }
    if (!/\.(ts|tsx)$/.test(entry.name)) continue
    if (/\.test\.(ts|tsx)$/.test(entry.name)) continue
    if (entry.name === 'database.types.ts') continue
    results.push(full)
  }
  return results
}

describe('frontend code quality guardrails', () => {
  const files = collectProductionSourceFiles(SRC_ROOT)

  it('forbids linter suppressions, ts-ignore directives, and `as any` casts in production code', () => {
    expect(files.length).toBeGreaterThan(20)
    const violations: string[] = []
    for (const file of files) {
      const rel = relative(SRC_ROOT, file).replaceAll('\\', '/')
      const lines = readFileSync(file, 'utf8').split(/\r?\n/)
      lines.forEach((line, index) => {
        for (const { label, pattern } of FORBIDDEN_PATTERNS) {
          if (pattern.test(line)) violations.push(`${rel}:${index + 1} (${label})`)
        }
      })
    }
    expect(violations).toEqual([])
  })

  it(`keeps every production module at or below ${MAX_SOURCE_FILE_LINES} lines`, () => {
    const oversized: string[] = []
    for (const file of files) {
      const rel = relative(SRC_ROOT, file).replaceAll('\\', '/')
      const lineCount = readFileSync(file, 'utf8').replace(/\r?\n$/, '').split(/\r?\n/).length
      if (lineCount > MAX_SOURCE_FILE_LINES) oversized.push(`${rel} (${lineCount} lines)`)
    }
    expect(oversized).toEqual([])
  })
})
