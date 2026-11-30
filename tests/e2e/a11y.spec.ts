// Accessibility of every registry fixture, audited with axe-core on the dev
// gallery (REQ-REG-09, NFR-09).
import { afterAll, afterEach, beforeAll, beforeEach, expect, test } from 'bun:test'
import { readFileSync } from 'node:fs'
import { type Browser, type Page } from 'playwright-core'
import { launchBrowser, startShop, type Shop } from './harness'

const axeSource = readFileSync(new URL('./node_modules/axe-core/axe.min.js', import.meta.url), 'utf8')

type AxeNode = { target: string[]; fixture: string }
type AxeViolation = { id: string; impact: string | null; help: string; nodes: AxeNode[] }

let shop: Shop
let browser: Browser
let page: Page

beforeAll(async () => {
  shop = await startShop({ gxdev: true })
  browser = await launchBrowser()
}, 180000)

afterAll(async () => {
  await Bun.sleep(300)
  await Bun.sleep(100)
  shop?.stop()
})

beforeEach(async () => {
  page = await browser.newPage()
  await page.goto(shop.url + '/_gx/gallery')
  await page.waitForSelector('section[data-fixture]')
  // Audit settled styles: a running color transition would report the
  // transition start value against the new theme.
  await page.addStyleTag({ content: '*,*::before,*::after{transition:none!important;animation:none!important}' })
  // An island draws its part in the browser, and an island with the default
  // load strategy waits until it is near the viewport. The audit reads each
  // component as a user sees it, so every island mounts first (REQ-REG-14).
  await page.evaluate(async () => {
    for (const island of document.querySelectorAll('gx-island')) {
      island.scrollIntoView()
      for (let i = 0; i < 200 && !island.matches(':state(mounted)'); i++) {
        await new Promise((resolve) => setTimeout(resolve, 25))
      }
      if (!island.matches(':state(mounted)')) throw new Error(`the island ${island.getAttribute('name')} did not mount`)
    }
    scrollTo(0, 0)
  })
  await page.addScriptTag({ content: axeSource })
})

afterEach(async () => {
  try {
    await page?.close()
  } catch {
    // already closed
  }
})

// audit runs axe once over every registry fixture section and returns the
// serious and critical findings. The gallery chrome and the shop's own
// missing sections stay out of the audit. One run over all sections finds
// what one run per section finds: a rule that compares nodes, such as
// duplicate ids or frame titles, compares them over all sections at once.
// Each node names the fixture section that holds it.
async function audit(): Promise<AxeViolation[]> {
  const violations = await page.evaluate(async () => {
    type Found = { target: string[]; element?: Element; fixture?: string }
    type Result = { violations: { nodes: Found[] }[] }
    const axe = (window as unknown as { axe: { run: (ctx: unknown, opts: unknown) => Promise<Result> } }).axe
    const sections = [...document.querySelectorAll('section.fixture:not(.missing)[data-package*="/ui/"]')]
    if (sections.length === 0) throw new Error('the gallery has no registry fixture sections')
    const result = await axe.run({ include: sections }, { elementRef: true, resultTypes: ['violations'] })
    // fixtureOf walks out of shadow roots to the fixture section.
    const fixtureOf = (el: Element | undefined): string => {
      let at: Element | null = el ?? null
      while (at) {
        const section = at.closest('section[data-fixture]')
        if (section) return section.getAttribute('data-fixture') ?? '?'
        const root = at.getRootNode()
        at = root instanceof ShadowRoot ? root.host : null
      }
      return '?'
    }
    for (const v of result.violations) {
      for (const n of v.nodes) {
        n.fixture = fixtureOf(n.element)
        delete n.element
      }
    }
    return result.violations
  })
  return (violations as AxeViolation[]).filter((v) => v.impact === 'serious' || v.impact === 'critical')
}

// report renders the findings with the fixture that owns each node.
function report(violations: AxeViolation[]): string {
  return violations
    .map((v) => {
      const nodes = v.nodes.map((n) => `${n.fixture}: ${n.target.join(' ')}`).join('\n    ')
      return `${v.id} (${v.impact}): ${v.help}\n    ${nodes}`
    })
    .join('\n')
}

test('REQ-REG-09 the gallery has no serious axe violations in the light theme', async () => {
  const violations = await audit()
  expect(report(violations)).toBe('')
})

test('NFR-09 the gallery has no serious axe violations in the dark theme', async () => {
  await page.evaluate(() => document.documentElement.classList.add('dark'))
  const violations = await audit()
  expect(report(violations)).toBe('')
})
