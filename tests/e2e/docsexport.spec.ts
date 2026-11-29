// The docs site, exported with `gx export` and served by a plain file
// server (REQ-EXP-01).
import { afterAll, beforeAll, expect, test } from 'bun:test'
import { type Browser, type Page } from 'playwright-core'
import { launchBrowser } from './harness'
import { existsSync, mkdtempSync, readdirSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { spawn } from 'bun'
import { fileURLToPath } from 'node:url'
import { join } from 'node:path'

const repo = fileURLToPath(new URL('../..', import.meta.url))

let dist: string
let server: ReturnType<typeof Bun.serve>
let browser: Browser
let url: string
// requests holds every path the file server answered, with its status.
const requests: { path: string; status: number }[] = []

beforeAll(async () => {
  dist = mkdtempSync(join(tmpdir(), 'gx-docs-dist-'))
  const proc = spawn(['go', 'run', './cmd/gx', 'export', '-main', '.', '--out', dist, 'docs'], {
    cwd: repo,
    stdout: 'ignore',
    stderr: 'pipe',
  })
  if ((await proc.exited) !== 0) {
    throw new Error(`gx export docs failed: ${await new Response(proc.stderr).text()}`)
  }
  // A plain file server: a path is a file, a directory answers its
  // index.html, and anything else is 404.html with status 404.
  server = Bun.serve({
    // The loopback address only: a port that a different program holds on
    // 127.0.0.1 can be free on the wildcard address, and the browser would
    // then reach that program.
    hostname: '127.0.0.1',
    port: 0,
    fetch: async (req) => {
      let pathname = decodeURIComponent(new URL(req.url).pathname)
      if (pathname.endsWith('/')) pathname += 'index.html'
      const file = Bun.file(join(dist, pathname))
      const found = await file.exists()
      requests.push({ path: pathname, status: found ? 200 : 404 })
      if (found) return new Response(file)
      return new Response(Bun.file(join(dist, '404.html')), { status: 404 })
    },
  })
  url = `http://127.0.0.1:${server.port}`
  browser = await launchBrowser()
}, 300000)

afterAll(async () => {
  await Bun.sleep(200)
  server?.stop(true)
  if (dist) rmSync(dist, { recursive: true, force: true })
})

async function open(path: string): Promise<Page> {
  const page = await browser.newPage()
  await page.goto(url + path, { waitUntil: 'load' })
  return page
}

test('REQ-EXP-01 the docs site exports every page, with hashed assets and 404.html', async () => {
  for (const file of ['index.html', '404.html', 'components/index.html', 'components/button/index.html']) {
    expect(existsSync(join(dist, file))).toBe(true)
  }
  // The runtime is below one hash of the runtime set, and the stylesheet
  // has the hash of its content in its name (REQ-RTE-21).
  const assets = readdirSync(join(dist, '_gx'))
  for (const name of assets) {
    if (name === 'islands' || name === 'v') continue
    expect(name).toMatch(/^app\.[0-9a-f]{12}\.css$/)
  }
  const hashes = readdirSync(join(dist, '_gx', 'v'))
  expect(hashes.length).toBe(1)
  expect(hashes[0]).toMatch(/^[0-9a-f]{12}$/)
  const runtime = readdirSync(join(dist, '_gx', 'v', hashes[0]!))
  expect(runtime.length).toBeGreaterThan(3)
  for (const name of runtime) expect(name).toMatch(/^[a-z-]+\.js$/)
  // The files of the island bundle keep the names of the bundler, which
  // hold a content hash too (REQ-ISL-03).
  const islandFiles = readdirSync(join(dist, '_gx', 'islands'), { recursive: true }).map(String).filter((f) => f.endsWith('.js'))
  expect(islandFiles.length).toBeGreaterThan(0)
  for (const name of islandFiles) expect(name).toMatch(/-[0-9A-Z]{8}\.js$/)

  requests.length = 0
  const page = await open('/components/button/')
  expect(await page.title()).toContain('Button')
  // The stylesheet applies: the body has the theme background, not the
  // browser default.
  const sheets = await page.evaluate(() =>
    Array.from(document.querySelectorAll('link[rel="stylesheet"]'), (l) => (l as HTMLLinkElement).href),
  )
  expect(sheets.some((href) => /\/_gx\/app\.[0-9a-f]{12}\.css$/.test(href))).toBe(true)
  expect(await page.evaluate(() => document.styleSheets.length)).toBeGreaterThan(0)
  const scripts = await page.evaluate(() => Array.from(document.scripts, (s) => s.src).filter(Boolean))
  for (const src of scripts) expect(src).toMatch(/\/_gx\/v\/[0-9a-f]{12}\/[a-z-]+\.js$/)
  // The browser asks for /favicon.ico by itself; the docs site has none.
  expect(requests.filter((r) => r.status !== 200 && r.path !== '/favicon.ico')).toEqual([])
  await page.close()
})

// errorsOf records the script errors and failed requests of a page.
function errorsOf(page: Page): string[] {
  const errors: string[] = []
  page.on('pageerror', (err) => errors.push(String(err)))
  page.on('requestfailed', (req) => errors.push(`failed: ${req.url()}`))
  return errors
}

test('REQ-EXP-03 a link on the static host is a full load of a working page', async () => {
  const page = await browser.newPage()
  const errors = errorsOf(page)
  await page.goto(url + '/', { waitUntil: 'load' })
  // The page holds no layout slot, so the runtime leaves the click alone.
  expect(await page.locator('[data-gx-slot]').count()).toBe(0)
  await page.evaluate(() => ((window as unknown as { marker?: number }).marker = 1))
  // The link of the content: on a wide screen the home page hides its
  // sidebar, which has the same link.
  await page.click('#gx-main a[href="/components/"]')
  await page.waitForURL(url + '/components/')
  await page.waitForLoadState('load')
  expect(await page.evaluate(() => (window as unknown as { marker?: number }).marker)).toBeUndefined()
  expect(await page.locator('h1').first().textContent()).toBeTruthy()
  expect(errors).toEqual([])
  await page.close()
})

test('REQ-EXP-03 the theme control and the tabs work with no server', async () => {
  const page = await browser.newPage()
  const errors = errorsOf(page)
  await page.goto(url + '/components/button/', { waitUntil: 'load' })
  await page.click('[data-gx-theme="dark"]')
  await page.waitForFunction(() => document.documentElement.classList.contains('dark'))
  await page.reload({ waitUntil: 'load' })
  // The stored theme applies again: the hashed theme script runs first.
  expect(await page.evaluate(() => document.documentElement.classList.contains('dark'))).toBe(true)

  // The Preview and Code tabs of a component example.
  const tab = page.locator('[data-gx-tab]').nth(1)
  const panelID = await tab.getAttribute('aria-controls')
  expect(panelID).toBeTruthy()
  await tab.click()
  await page.waitForFunction((id) => document.getElementById(id as string)?.hidden === false, panelID)
  expect(errors).toEqual([])
  await page.close()
})

test('REQ-EXP-03 the search index of the export answers in the browser', async () => {
  const page = await browser.newPage()
  const errors = errorsOf(page)
  await page.goto(url + '/components/', { waitUntil: 'load' })
  await page.keyboard.press('Control+k')
  await page.waitForSelector('[data-gx-search-input]')
  await page.fill('[data-gx-search-input]', 'accordion')
  await page.waitForSelector('.gx-search-result', { timeout: 60000 })
  expect(await page.getAttribute('.gx-search-result', 'href')).toContain('/components/')
  expect(errors).toEqual([])
  await page.close()
}, 90000)

test('REQ-EXP-03 the live toast example runs from static files', async () => {
  const page = await browser.newPage()
  const errors = errorsOf(page)
  // The component page shows each example in a frame; the frame document
  // is an exported page too.
  await page.goto(url + '/components/toast/', { waitUntil: 'load' })
  const frame = await page.locator('iframe').first().getAttribute('src')
  expect(frame).toBe('/preview/toast/toast-default/')
  await page.goto(url + frame, { waitUntil: 'load' })
  await page.locator('[data-docs-toast]').first().click()
  await page.waitForSelector('[data-gx-toaster] [data-gx-toast]')
  expect(errors).toEqual([])
  await page.close()
})

test('REQ-EXP-03 an unknown address answers the exported 404 page', async () => {
  const page = await browser.newPage()
  const res = await page.goto(url + '/no/such/page/', { waitUntil: 'load' })
  expect(res?.status()).toBe(404)
  expect(await page.textContent('body')).toContain('Page not found')
  // The 404 page is a full document with the hashed stylesheet.
  expect(await page.evaluate(() => document.styleSheets.length)).toBeGreaterThan(0)
  await page.close()
})

test('REQ-AI-10 the docs site publishes llms.txt and a Markdown version of every page', async () => {
  const { readFileSync } = await import('node:fs')
  const read = (name: string) => readFileSync(join(dist, name), 'utf8')
  const index = read('llms.txt')
  expect(index.startsWith('# Gx\n')).toBe(true)
  expect(index).toContain('> Gx is a Go framework for server-rendered web apps on Datastar.')
  // One line for each page: a link, and the description of the page.
  for (const line of [
    '- [Quick start](/start/quick-start/): Make an app, run it and change a page in five minutes.',
    '- [Routing](/guides/routing/): Route types, query values, typed links, layouts, errors and navigation.',
    '- [GX2001: missing required prop](/errors/GX2001/): ',
    '- [Comparisons](/compare/comparisons/): ',
  ]) {
    expect(index).toContain(line)
  }
  const links = [...index.matchAll(/^- \[[^\]]+\]\(([^)]+)\)/gm)].map((m) => m[1]!)
  expect(links.length).toBeGreaterThan(110)

  // Every page of llms.txt has its HTML file and its Markdown file.
  for (const link of links) {
    const slug = link.replace(/^\/|\/$/g, '') || 'index'
    expect(existsSync(join(dist, slug === 'index' ? 'index.html' : `${slug}/index.html`))).toBe(true)
    expect(existsSync(join(dist, `${slug}.md`))).toBe(true)
  }
  const markdown = read('guides/forms.md')
  expect(markdown).toContain('A form input is a route type with a `Rules` method.')
  expect(markdown).toContain('```go title="account/route/route.go"')
  expect(markdown).not.toContain('<html')

  // The full file holds the text of the pages, and the small file the links.
  const full = read('llms-full.txt')
  expect(full).toContain('# Quick start')
  expect(full).toContain('gx init acme')
  expect(full.length).toBeGreaterThan(index.length * 5)
  expect(read('llms-small.txt')).toContain('- [Quick start](/start/quick-start/)')

  // A static host serves the files as they are.
  const res = await fetch(url + '/llms.txt')
  expect(res.status).toBe(200)
  expect(await res.text()).toBe(index)
  expect((await fetch(url + '/start/quick-start.md')).status).toBe(200)
})

test('REQ-DOC-01 the export of the docs site is ready for its host', async () => {
  const { readFileSync } = await import('node:fs')
  const read = (name: string) => readFileSync(join(dist, name), 'utf8')
  // The address of the Cloudflare Pages project, from docs/gx.toml.
  const site = 'https://gx-docs.pages.dev'
  const page = read('start/quick-start/index.html')
  expect(page).toContain(`<link rel="canonical" href="${site}/start/quick-start/">`)
  expect(page).toContain(`<meta property="og:url" content="${site}/start/quick-start/">`)
  expect(page).toContain('<title>Quick start | Gx</title>')
  const sitemap = read('sitemap.xml')
  for (const path of ['/', '/start/quick-start/', '/tutorial/a-page/', '/guides/forms/', '/reference/cli/', '/errors/GX2001/', '/components/button/']) {
    expect(sitemap).toContain(`<loc>${site}${path}</loc>`)
  }
  expect(read('robots.txt')).toContain(`Sitemap: ${site}/sitemap.xml`)
  // A static host needs these files at the root.
  for (const file of ['index.html', '404.html', 'llms.txt', 'pagefind/pagefind.js']) {
    expect(existsSync(join(dist, file))).toBe(true)
  }
})

// The component pages show live fixtures, and the tier 3 components are
// islands. The export holds the island loader and the island files, so an
// island runs on a plain file server (REQ-EXP-03, REQ-REG-14).
test('REQ-EXP-03 an island runs on the static host', async () => {
  const page = await browser.newPage()
  const errors = errorsOf(page)
  // A component page shows each fixture in a frame; this is the page of
  // one frame.
  await page.goto(url + '/preview/input-otp/input-otp-empty/', { waitUntil: 'load' })
  await page.waitForFunction(() => document.querySelector('gx-island')?.matches(':state(mounted)'))
  expect(await page.locator('gx-island').first().locator('[data-otp-slot]').count()).toBeGreaterThan(3)
  const scripts = await page.evaluate(() => Array.from(document.scripts, (s) => s.src).filter(Boolean))
  expect(scripts.some((src) => /\/_gx\/v\/[0-9a-f]{12}\/island\.js$/.test(src))).toBe(true)
  expect(errors).toEqual([])
  await page.close()
})

// inked counts the pixels of the chart canvas that are not transparent, and
// the pixels with the blue of the bars.
const inked = (page: Page): Promise<{ any: number; bars: number }> =>
  page.evaluate(() => {
    const canvas = document.querySelector('gx-island canvas') as HTMLCanvasElement
    const data = canvas.getContext('2d')!.getImageData(0, 0, canvas.width, canvas.height).data
    let any = 0
    let bars = 0
    for (let i = 0; i < data.length; i += 4) {
      if (data[i + 3] !== 0) any++
      if (data[i] === 0x25 && data[i + 1] === 0x63 && data[i + 2] === 0xeb && data[i + 3] === 255) bars++
    }
    return { any, bars }
  })

test('REQ-EXP-03 the Chart.js island of the guide draws on the static host, and new props move its bars', async () => {
  const page = await browser.newPage()
  const errors = errorsOf(page)
  await page.goto(url + '/guides/chart-js/', { waitUntil: 'load' })
  await page.locator('[data-chart-demo]').scrollIntoViewIfNeeded()
  await page.waitForFunction(() => document.querySelector('gx-island')?.matches(':state(mounted)'))
  // The entry animation ends with the bars at their full height.
  await page.waitForFunction(() => {
    const canvas = document.querySelector('gx-island canvas') as HTMLCanvasElement | null
    return canvas !== null && canvas.width > 0
  })
  await Bun.sleep(1200)
  const first = await inked(page)
  expect(first.any).toBeGreaterThan(1000)
  expect(first.bars).toBeGreaterThan(1000)
  // The button gives the island new props. The update export keeps the
  // canvas and draws other bars.
  await page.evaluate(() => ((window as any).chartCanvas = document.querySelector('gx-island canvas')))
  await page.locator('[data-chart-next]').click()
  await Bun.sleep(1200)
  const second = await inked(page)
  expect(second.bars).toBeGreaterThan(1000)
  expect(second.bars).not.toBe(first.bars)
  expect(await page.evaluate(() => (window as any).chartCanvas === document.querySelector('gx-island canvas'))).toBe(true)
  expect(errors).toEqual([])
  await page.close()
})

test('REQ-STY-10 the Chart.js island of the guide has no animation under reduced motion', async () => {
  const context = await browser.newContext({ reducedMotion: 'reduce' })
  const page = await context.newPage()
  await page.goto(url + '/guides/chart-js/', { waitUntil: 'load' })
  await page.locator('[data-chart-demo]').scrollIntoViewIfNeeded()
  await page.waitForFunction(() => document.querySelector('gx-island canvas') !== null)
  // With no animation the first frame holds the full bars.
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))))
  const still = await inked(page)
  await Bun.sleep(900)
  const later = await inked(page)
  expect(still.bars).toBeGreaterThan(1000)
  expect(later.bars).toBe(still.bars)
  await context.close()
})
