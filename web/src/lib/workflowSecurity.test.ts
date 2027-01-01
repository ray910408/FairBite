/// <reference types="node" />
import { readFileSync, readdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const WORKFLOWS_DIR = fileURLToPath(new URL('../../../.github/workflows/', import.meta.url))

function readWorkflow(name: string): string {
  return readFileSync(`${WORKFLOWS_DIR}/${name}`, 'utf8')
}

describe('GitHub Actions security and efficiency guardrails', () => {
  it('runs cross-language contract tests when only their web inputs change', () => {
    const ci = readWorkflow('ci.yml')
    const filter = (job: string) => {
      const rule = ci.match(new RegExp("has_match '([^']+)'; then " + job + '=true'))
      if (!rule) throw new Error('missing workflow filter for ' + job)
      return new RegExp(rule[1])
    }
    const server = filter('SERVER')
    const db = filter('DB')
    for (const name of ['labels', 'authErrors', 'shortlist', 'votes', 'roomRules']) {
      const path = 'web/src/lib/' + name + '.ts'
      expect(server.test(path), path).toBe(true)
      expect(db.test(path), path).toBe(name === 'labels')
    }
    expect(server.test('web/src/lib/labels.test.ts')).toBe(false)
  })

  it('avoids YAML syntax pitfalls such as tab indentation and single-line quoted run scalars', () => {
    for (const file of readdirSync(WORKFLOWS_DIR).filter(name => /\.ya?ml$/.test(name))) {
      const lines = readWorkflow(file).split(/\r?\n/)
      lines.forEach((line, index) => {
        expect(line, `${file}:${index + 1} uses tab indentation`).not.toMatch(/^\t/)
        expect(line, `${file}:${index + 1} single-line run starts with quote; use run: |`).not.toMatch(
          /^\s*(?:-\s*)?run:\s*['"]/,
        )
      })
    }
  })

  it('pins every external workflow action to an immutable commit', () => {
    for (const file of readdirSync(WORKFLOWS_DIR).filter(name => /\.ya?ml$/.test(name))) {
      const source = readWorkflow(file)
      const actions = [...source.matchAll(/^\s*(?:-\s*)?uses:\s*(\S+)/gm)].map(match => match[1])
      expect(actions.length, file).toBeGreaterThan(0)
      for (const action of actions) expect(action, `${file}: ${action}`).toMatch(/^[\w-]+\/[\w./-]+@[a-f0-9]{40}$/)
    }
  })

  it('keeps CI path filtering, concurrency cancellation, cached linting, detached background start, and Playwright cache', () => {
    const ci = readWorkflow('ci.yml')
    expect(ci).toContain('cancel-in-progress: true')
    expect(ci).toMatch(/^\s{2}changes:/m)
    expect(ci).toMatch(/^\s{2}ci-gate:/m)
    expect(ci).toContain('golangci/golangci-lint-action@')
    expect(ci).not.toContain('go run honnef.co/go/tools/cmd/staticcheck')
    expect(ci).toContain('actions/cache@')
    expect(ci).toContain('--only-shell')
    expect(ci).toContain('</dev/null &')
    expect(ci).toContain('timeout-minutes:')
  })

  it('triggers deploy only after CI succeeds, respects cancellation, isolates secrets, and preserves DB -> API -> Web order', () => {
    const deploy = readWorkflow('deploy-pages.yml')
    expect(deploy).toContain('workflow_run:')
    expect(deploy).not.toMatch(/^on:\r?\n\s+push:/m)
    expect(deploy).toMatch(/^\s{2}plan:/m)
    expect(deploy).toContain('version.json')
    expect(deploy).toContain('persist-credentials: false')
    expect(deploy).not.toContain('always()')
    expect(deploy).toContain('!cancelled()')
    expect(deploy).toMatch(/^\s{2}migrate:[\s\S]*?needs:\s*\[plan,\s*verify\]/m)
    expect(deploy).toMatch(/^\s{2}deploy-api:[\s\S]*?needs:\s*\[plan,\s*verify,\s*migrate\]/m)
    expect(deploy).toMatch(/^\s{2}build:[\s\S]*?needs:\s*\[plan,\s*verify,\s*migrate,\s*deploy-api\]/m)
    expect(deploy).toMatch(/^\s{2}deploy:[\s\S]*?needs:\s*build/m)
  })

  // CI 觸發時 verify 是 skipped；下游 job 沒寫 !cancelled() 就套預設的 success()，會跟著被略過而整個 run 照樣是綠的
  it('keeps every job downstream of the skippable verify job running', () => {
    const jobs = readWorkflow('deploy-pages.yml').split(/^jobs:\r?$/m)[1].split(/^ {2}(?=[\w-]+:\r?$)/m).slice(1)
    const downstream = jobs.filter(job => !/^(plan|verify):/.test(job))
    expect(downstream.map(job => job.split(':')[0])).toEqual(['migrate', 'deploy-api', 'build', 'deploy'])
    for (const job of downstream) expect(job, job.split(':')[0]).toMatch(/^ {4}if: >-\r?\n {6}!cancelled\(\) &&/m)
  })
})
