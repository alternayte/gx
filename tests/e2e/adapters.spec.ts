// The adapter contract (REQ-ACT-09): one app with no signals, one build, the
// same scenarios under Datastar and under htmx. The htmx app runs under a
// strict Content-Security-Policy with no 'unsafe-eval' (SI-11).
import { afterAll, afterEach, beforeAll, expect, test } from 'bun:test'
import { type Browser, type Page } from 'playwright-core'
import { freePort, launchBrowser } from './harness'
import { cpSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { spawn, type Subprocess } from 'bun'
import { fileURLToPath } from 'node:url'
import { join } from 'node:path'

const repo = fileURLToPath(new URL('../..', import.meta.url))
const axeSource = readFileSync(new URL('./node_modules/axe-core/axe.min.js', import.meta.url), 'utf8')
const adapters = ['datastar', 'htmx'] as const
type Adapter = (typeof adapters)[number]

let dir: string
let browser: Browser
let page: Page
let problems: string[] = []
const apps: Subprocess[] = []
const urls = {} as Record<Adapter, string>

async function run(argv: string[], cwd: string): Promise<void> {
  const proc = spawn(argv, { cwd, env: { ...process.env, GOFLAGS: '-mod=mod' }, stdout: 'pipe', stderr: 'pipe' })
  const code = await proc.exited
  if (code !== 0) {
    const out = (await new Response(proc.stdout).text()) + (await new Response(proc.stderr).text())
    throw new Error(`${argv.join(' ')} failed: ${out}`)
  }
}

async function waitForUrl(target: string, timeout = 30000): Promise<void> {
  const deadline = Date.now() + timeout
  for (;;) {
    try {
      const res = await fetch(target)
      if (res.ok) return
    } catch {
      // not up yet
    }
    if (Date.now() > deadline) throw new Error(`app did not start at ${target}`)
    await Bun.sleep(100)
  }
}

beforeAll(async () => {
  dir = mkdtempSync(join(tmpdir(), 'gx-adapters-'))
  cpSync(join(repo, 'tests', 'e2e', 'adapterapp'), dir, { recursive: true })
  // The copied module needs an absolute replace to the repo.
  const goMod = join(dir, 'go.mod')
  writeFileSync(goMod, (await Bun.file(goMod).text()).replace('=> ../../..', `=> ${repo}`))
  await run(['go', 'mod', 'tidy'], dir)
  // gx.toml names htmx, so the compiler would report a signal (GX4006).
  await run(['go', 'run', './cmd/gx', 'generate', dir], repo)
  await run(['go', 'build', '-o', 'app', '.'], dir)
  for (const adapter of adapters) {
    const port = await freePort()
    urls[adapter] = `http://127.0.0.1:${port}`
    apps.push(
      spawn([join(dir, 'app')], {
        cwd: dir,
        env: { ...process.env, ADAPTER: adapter, PORT: String(port) },
        stdout: 'ignore',
        stderr: 'ignore',
      }),
    )
  }
  for (const adapter of adapters) await waitForUrl(urls[adapter] + '/')
  browser = await launchBrowser()
}, 240000)

afterAll(async () => {
  await Bun.sleep(300)
  for (const app of apps) app.kill()
  if (dir) rmSync(dir, { recursive: true, force: true })
})

afterEach(async () => {
  try {
    await page?.close()
  } catch {
    // already closed
  }
})

// open loads a page and records every console error, page error and CSP
// violation, so a test can require that the page had none.
async function open(adapter: Adapter, path: string): Promise<void> {
  problems = []
  page = await browser.newPage()
  page.on('console', (m) => {
    // A failed request is in the list with its address, from the response.
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) problems.push(m.text())
  })
  page.on('response', (r) => {
    // The app has no icon.
    if (r.status() >= 400 && !r.url().endsWith('/favicon.ico')) problems.push(`${r.status()} ${r.url()}`)
  })
  page.on('pageerror', (e) => problems.push(String(e)))
  await page.addInitScript(() => {
    document.addEventListener('securitypolicyviolation', (e) => console.error(`csp: ${e.violatedDirective} ${e.blockedURI}`))
    // The domain events that reach the document (REQ-ISL-17).
    ;(window as any).boardEvents = []
    document.addEventListener('board-changed', (e) => {
      const detail = (e as CustomEvent).detail
      ;(window as any).boardEvents.push({ count: detail.count, note: detail.note, bubbles: e.bubbles })
    })
  })
  await page.goto(urls[adapter] + path)
  // The adapter is ready when the load action has run.
  if (path === '/') await waitForText('#lazy-value', '1')
}

async function waitForText(selector: string, want: string, timeout = 5000): Promise<void> {
  const deadline = Date.now() + timeout
  let last = ''
  for (;;) {
    last = ((await page.textContent(selector).catch(() => '')) ?? '').trim()
    if (last === want) return
    if (Date.now() > deadline) throw new Error(`timeout: ${selector} = ${JSON.stringify(last)}, want ${JSON.stringify(want)}`)
    await Bun.sleep(25)
  }
}

async function waitFor(what: string, check: () => Promise<boolean>, timeout = 5000): Promise<void> {
  const deadline = Date.now() + timeout
  for (;;) {
    if (await check()) return
    if (Date.now() > deadline) throw new Error(`timeout: ${what}`)
    await Bun.sleep(25)
  }
}

const number = async (selector: string): Promise<number> => Number(((await page.textContent(selector)) ?? '').trim())

// stay marks the document, and stayed reads the mark: a full load drops it.
const stay = (): Promise<void> => page.evaluate(() => void ((window as unknown as { stay: boolean }).stay = true))
const stayed = (): Promise<boolean | undefined> => page.evaluate(() => (window as unknown as { stay?: boolean }).stay)

// documents lists the path of each document request of the page from now.
function documents(): string[] {
  const out: string[] = []
  page.on('request', (r) => {
    if (r.resourceType() === 'document') out.push(new URL(r.url()).pathname)
  })
  return out
}

// navAnswers lists the answers of the Gx-Nav requests of one path from now.
function navAnswers(path: string): { nav: string; length: string }[] {
  const out: { nav: string; length: string }[] = []
  page.on('response', (r) => {
    if (new URL(r.url()).pathname !== path || !r.request().headers()['gx-nav']) return
    // The page can be gone before the body is read: the length tells.
    out.push({ nav: r.headers()['gx-nav'] ?? '', length: r.headers()['content-length'] ?? '' })
  })
  return out
}

// link adds a link of the layout to the page.
const link = (id: string, href: string): Promise<void> =>
  page.evaluate(
    ([id, href]) => {
      const a = document.createElement('a')
      a.id = id
      a.href = href
      a.textContent = id
      document.querySelector('#nav-about')!.after(a)
    },
    [id, href],
  )

for (const adapter of adapters) {
  test(`REQ-ACT-09 ${adapter}: the page loads the scripts of its adapter only`, async () => {
    await open(adapter, '/')
    const scripts = await page.$$eval('script[src]', (els) => els.map((el) => el.getAttribute('src') ?? ''))
    const other = adapter === 'htmx' ? 'datastar' : 'htmx'
    expect(scripts.some((src) => src.includes(adapter))).toBe(true)
    expect(scripts.some((src) => src.includes(other))).toBe(false)
    const csp = (await (await fetch(urls[adapter] + '/')).headers.get('Content-Security-Policy')) ?? ''
    expect(csp).toContain("'strict-dynamic'")
    // SI-11: htmx needs no 'unsafe-eval'.
    expect(csp.includes("'unsafe-eval'")).toBe(adapter === 'datastar')
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: a morph patch changes the element in place`, async () => {
    await open(adapter, '/')
    const before = await number('#inc-value')
    await page.evaluate(() => {
      ;(document.querySelector('#inc-value') as Element & { kept?: boolean }).kept = true
    })
    await page.click('#inc')
    await waitForText('#inc-value', String(before + 1))
    await page.click('#inc')
    await waitForText('#inc-value', String(before + 2))
    // A morph keeps the element.
    expect(await page.evaluate(() => (document.querySelector('#inc-value') as Element & { kept?: boolean }).kept)).toBe(true)
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: append and prepend put the node inside the target`, async () => {
    await open(adapter, '/')
    await page.click('#last')
    await waitFor('the appended node', async () => ((await page.textContent('[data-list] > :last-child')) ?? '').startsWith('last '))
    await page.click('#first')
    await waitFor('the prepended node', async () => ((await page.textContent('[data-list] > :first-child')) ?? '').startsWith('first '))
    expect(await page.$$eval('[data-list] > *', (els) => els.length)).toBe(3)
    expect(((await page.textContent('[data-list] > :nth-child(2)')) ?? '').trim()).toBe('start')
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: replace puts a new element in the place of the target`, async () => {
    await open(adapter, '/')
    await page.evaluate(() => {
      ;(document.querySelector('#swap') as Element & { kept?: boolean }).kept = true
    })
    await page.click('#swap-it')
    await waitForText('#swap', 'new')
    expect(await page.evaluate(() => (document.querySelector('#swap') as Element & { kept?: boolean }).kept ?? false)).toBe(false)
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: remove deletes the target`, async () => {
    await open(adapter, '/')
    expect(await page.$('#gone')).not.toBeNull()
    await page.click('#drop')
    await waitFor('the removed node', async () => (await page.$('#gone')) === null)
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: a redirect goes to the page`, async () => {
    await open(adapter, '/')
    await page.click('#leave')
    await page.waitForSelector('#about')
    expect(new URL(page.url()).pathname).toBe('/about')
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: a toast arrives in the toaster`, async () => {
    await open(adapter, '/')
    await page.click('#notify')
    await page.waitForSelector('#gx-toaster [data-gx-toast][data-kind="success"]')
    expect((await page.textContent('#gx-toaster [data-gx-toast]')) ?? '').toContain('Saved')
    await page.click('#notify')
    await waitFor('the second toast', async () => (await page.$$('#gx-toaster [data-gx-toast]')).length === 2)
    expect(problems).toEqual([])
  })

  test(`REQ-ISL-17 ${adapter}: an action dispatches a domain event on the page`, async () => {
    await open(adapter, '/')
    await page.click('#emit')
    await waitFor('the event', async () => (await page.evaluate(() => (window as any).boardEvents.length)) === 1)
    expect(await page.evaluate(() => (window as any).boardEvents)).toEqual([{ count: 3, note: "$qty @post('/x') wörld <b>", bubbles: true }])
    // A second click is a second event, and the answer left no element.
    await page.click('#emit')
    await waitFor('the second event', async () => (await page.evaluate(() => (window as any).boardEvents.length)) === 2)
    expect(await page.evaluate(() => document.querySelectorAll('span[hidden][data-init]').length)).toBe(0)
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: a handler error shows an error toast`, async () => {
    await open(adapter, '/')
    await page.click('#fail')
    await page.waitForSelector('#gx-toaster [data-gx-toast][data-kind="error"]')
    expect((await page.textContent('#gx-toaster [data-gx-toast]')) ?? '').toContain('the board is full')
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-10 ${adapter}: an error answer that is not from the adapter changes nothing`, async () => {
    await open(adapter, '/')
    const before = await number('#inc-value')
    // The first section holds no timer, so its content is stable.
    const html = await page.innerHTML('main section')
    // The app answers a write with a plain 403, as the CSRF check does.
    await page.evaluate(() => {
      document.cookie = 'refuse=1; path=/'
    })
    const [res] = await Promise.all([page.waitForResponse((r) => r.url().endsWith('/inc')), page.click('#inc')])
    expect(res.status()).toBe(403)
    expect(res.headers()['gx-answer']).toBeUndefined()
    await Bun.sleep(200)
    // The body of the answer is not in the element of the request.
    expect((await page.textContent('#inc')) ?? '').toBe('Add one')
    expect(await page.innerHTML('main section')).toBe(html)
    // The page works after the refused request.
    await page.evaluate(() => {
      document.cookie = 'refuse=; path=/; max-age=0'
    })
    await page.click('#inc')
    await waitForText('#inc-value', String(before + 1))
    expect(problems).toEqual([`403 ${urls[adapter]}/inc`])
  })

  test(`REQ-ACT-09 ${adapter}: an action with no answer changes nothing`, async () => {
    await open(adapter, '/')
    // The first sections hold no timer, so their content is stable.
    const stable = (): Promise<string> =>
      page.$$eval('main section', (els) => els.slice(0, 4).map((el) => el.textContent).join('|'))
    const before = await stable()
    const [res] = await Promise.all([page.waitForResponse((r) => r.url().endsWith('/quiet')), page.click('#quiet')])
    expect(res.status()).toBe(204)
    await Bun.sleep(100)
    expect(await stable()).toBe(before)
    expect(await page.$$eval('#gx-toaster [data-gx-toast]', (els) => els.length)).toBe(0)
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: a patch runs inside a view transition`, async () => {
    await open(adapter, '/')
    await page.evaluate(() => {
      const w = window as unknown as { transitions: number }
      w.transitions = 0
      const native = document.startViewTransition.bind(document)
      document.startViewTransition = ((cb: () => void) => {
        w.transitions++
        return native(cb)
      }) as typeof document.startViewTransition
    })
    await page.click('#fade')
    await waitForText('#fade-value', '1')
    expect(await page.evaluate(() => (window as unknown as { transitions: number }).transitions)).toBe(1)
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: load, visible and interval run their actions`, async () => {
    await open(adapter, '/')
    await waitForText('#lazy-value', '1')
    await waitFor('two interval runs', async () => (await number('#tick-value')) >= 2)
    // The element is below the viewport, so its action has not run.
    expect(await number('#seen-value')).toBe(0)
    await page.evaluate(() => document.querySelector('#seen-value')?.scrollIntoView())
    await waitForText('#seen-value', '1')
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: once, debounce, throttle, window and stop change when an action runs`, async () => {
    await open(adapter, '/')
    const start = {
      once: await number('#once-value'),
      slow: await number('#slow-value'),
      fast: await number('#fast-value'),
      key: await number('#key-value'),
      outer: await number('#outer-value'),
      inner: await number('#inner-value'),
    }
    // once: three presses, one call.
    for (let i = 0; i < 3; i++) await page.click('#once')
    await waitForText('#once-value', String(start.once + 1))
    // debounce: three fast presses, one call after the pause.
    for (let i = 0; i < 3; i++) await page.click('#slow')
    expect(await number('#slow-value')).toBe(start.slow)
    await waitForText('#slow-value', String(start.slow + 1))
    // throttle: three fast presses inside the period, one call.
    for (let i = 0; i < 3; i++) await page.click('#fast')
    await waitForText('#fast-value', String(start.fast + 1))
    // window: a key press anywhere on the page.
    await page.click('h1')
    await page.keyboard.press('a')
    await waitForText('#key-value', String(start.key + 1))
    // stop: the press does not reach the action of the parent.
    await page.click('#inner')
    await waitForText('#inner-value', String(start.inner + 1))
    await Bun.sleep(400)
    expect(await number('#once-value')).toBe(start.once + 1)
    expect(await number('#slow-value')).toBe(start.slow + 1)
    expect(await number('#fast-value')).toBe(start.fast + 1)
    expect(await number('#outer-value')).toBe(start.outer)
    await page.click('#outer', { position: { x: 2, y: 2 } })
    await waitForText('#outer-value', String(start.outer + 1))
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: a form shows a field error, keeps the value and redirects when valid`, async () => {
    await open(adapter, '/join')
    await page.waitForSelector('form[data-gx-form]')
    const error = 'form[data-gx-form] [role="alert"]'
    // Live validation on blur (REQ-FRM-06).
    await page.fill('form[data-gx-form] input[type="text"]', 'ab')
    await page.click('h1')
    await waitFor('the live error', async () => ((await page.textContent(error)) ?? '').trim() !== '')
    // A field error of the handler re-renders the form (REQ-ACT-10).
    await page.fill('form[data-gx-form] input[type="text"]', 'taken')
    await page.evaluate(() => {
      ;(window as unknown as { stay: boolean }).stay = true
    })
    await page.click('#join-submit')
    await waitFor('the handler error', async () => ((await page.textContent(error)) ?? '').includes('name.taken'))
    expect(await page.inputValue('form[data-gx-form] input[type="text"]')).toBe('taken')
    // The answer was a patch, not a page load.
    expect(await page.evaluate(() => (window as unknown as { stay?: boolean }).stay)).toBe(true)
    await page.fill('form[data-gx-form] input[type="text"]', 'robin')
    await page.click('#join-submit')
    await page.waitForSelector('#about')
    expect(new URL(page.url()).pathname).toBe('/about')
    expect(problems).toEqual([])
  })

  // slow delays the answers of one path, so a test sees the request in
  // flight. It counts the requests that the browser sends.
  async function slow(path: string): Promise<{ sent: number }> {
    const seen = { sent: 0 }
    await page.route(`**${path}`, async (route) => {
      seen.sent++
      await Bun.sleep(600)
      await route.continue()
    })
    return seen
  }

  test(`REQ-ACT-08 ${adapter}: a double click of a slow action sends one request and marks the button busy`, async () => {
    await open(adapter, '/')
    const seen = await slow('/count/busy')
    await page.dblclick('#busy')
    await waitFor('aria-busy on the button', async () => (await page.getAttribute('#busy', 'aria-busy')) === 'true')
    await waitForText('#busy-value', '1')
    await waitFor('the mark to go', async () => (await page.getAttribute('#busy', 'aria-busy')) === null)
    await Bun.sleep(300)
    expect(seen.sent).toBe(1)
    expect(await number('#busy-value')).toBe(1)
    // The button works again after the answer.
    await page.click('#busy')
    await waitForText('#busy-value', '2')
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-08 ${adapter}: a concurrent element sends a request for each click`, async () => {
    await open(adapter, '/')
    const seen = await slow('/count/many')
    await page.dblclick('#many')
    await waitFor('two requests', async () => seen.sent === 2)
    await waitFor('the mark to go', async () => (await page.getAttribute('#many', 'aria-busy')) === null, 8000)
    expect(seen.sent).toBe(2)
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-01 ${adapter}: a toast queued with a redirect shows on the next page, one time`, async () => {
    await open(adapter, '/join')
    await page.waitForSelector('form[data-gx-form]')
    await page.fill('form[data-gx-form] input[type="text"]', 'robin')
    await page.click('#join-submit')
    await page.waitForSelector('#about')
    await page.waitForSelector('#gx-toaster [data-gx-toast][data-kind="success"]')
    expect((await page.textContent('#gx-toaster')) ?? '').toContain('Joined')
    await page.reload()
    await page.waitForSelector('#about')
    expect(await page.$$('#gx-toaster [data-gx-toast]')).toHaveLength(0)
    expect(problems).toEqual([])
  })

  test(`REQ-FRM-05 ${adapter}: a submit that a middleware redirects to the sign-in page loads that page`, async () => {
    await open(adapter, '/join')
    await page.waitForSelector('form[data-gx-form]')
    await page.context().addCookies([{ name: 'signedout', value: '1', url: urls[adapter] }])
    await page.fill('form[data-gx-form] input[type="text"]', 'robin')
    await page.click('#join-submit')
    await page.waitForSelector('#signin')
    expect(new URL(page.url()).pathname).toBe('/signin')
    expect(await page.title()).toBe('Sign in')
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: an on: action that a middleware redirects to the sign-in page loads that page`, async () => {
    await open(adapter, '/')
    await page.context().addCookies([{ name: 'signedout', value: '1', url: urls[adapter] }])
    await page.click('#inc')
    await page.waitForSelector('#signin')
    expect(new URL(page.url()).pathname).toBe('/signin')
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: a link navigates inside the layout with no page load`, async () => {
    await open(adapter, '/')
    await page.evaluate(() => {
      ;(window as unknown as { stay: boolean }).stay = true
    })
    await page.click('#nav-about')
    await page.waitForSelector('#about')
    expect(new URL(page.url()).pathname).toBe('/about')
    expect(await page.title()).toBe('About the board')
    expect(await page.getAttribute('#nav-about', 'aria-current')).toBe('page')
    expect(await page.getAttribute('#nav-home', 'aria-current')).toBeNull()
    expect(await page.evaluate(() => (window as unknown as { stay?: boolean }).stay)).toBe(true)
    // The new page works: its actions run after a navigation back.
    await page.click('#nav-home')
    await page.waitForSelector('#home')
    const before = await number('#inc-value')
    await page.click('#inc')
    await waitForText('#inc-value', String(before + 1))
    await page.goBack()
    await page.waitForSelector('#about')
    expect(await page.evaluate(() => (window as unknown as { stay?: boolean }).stay)).toBe(true)
    expect(problems).toEqual([])
  })

  // publish changes the value of a topic key and publishes the key count
  // times from a goroutine of the app with no request (REQ-ACT-22).
  const publish = async (key: string, count = 1): Promise<void> => {
    const res = await fetch(`${urls[adapter]}/publish/${encodeURIComponent(key)}?count=${count}`, { method: 'POST' })
    expect(res.status).toBe(204)
  }

  // streams records the topic module and the topic streams that a page
  // asks for.
  const streams = (p: Page): string[] => {
    const seen: string[] = []
    p.on('request', (r) => {
      if (r.url().includes('/topic.js') || r.url().includes('/_gx/topics')) seen.push(r.url())
    })
    return seen
  }

  const waitStream = (seen: string[]): Promise<void> =>
    waitFor('the topic stream', async () => seen.some((u) => u.includes('/_gx/topics?t=')))

  test(`REQ-ACT-22 ${adapter}: a Publish from a goroutine morphs the page of the key within 1 s, and no other page`, async () => {
    problems = []
    page = await browser.newPage()
    const seen = streams(page)
    await page.goto(urls[adapter] + '/orders/orders:1')
    const other = await browser.newPage()
    const otherSeen = streams(other)
    try {
      await other.goto(urls[adapter] + '/orders/orders:2')
      await waitStream(seen)
      await waitStream(otherSeen)
      // The stream is open when the browser has its answer.
      await Bun.sleep(200)
      const value = await number('#orders-value')
      const runs = await number('#orders-runs')
      const otherValue = Number(((await other.textContent('#orders-value')) ?? '').trim())
      await publish('orders:1')
      const start = Date.now()
      await waitForText('#orders-value', String(value + 1), 1000)
      expect(Date.now() - start).toBeLessThan(1000)
      expect(await number('#orders-runs')).toBe(runs + 1)
      // A burst of Publish calls runs the action of the page one time.
      await publish('orders:1', 20)
      await waitForText('#orders-value', String(value + 2), 1000)
      await Bun.sleep(600)
      expect(await number('#orders-runs')).toBe(runs + 2)
      // The page of a different key does not change.
      expect(Number(((await other.textContent('#orders-value')) ?? '').trim())).toBe(otherValue)
      expect(await other.$$eval('[data-gx-topic]', (els) => els.length)).toBe(1)
      // A background event marks nothing busy.
      expect(await page.getAttribute('#orders', 'aria-busy')).toBeNull()
      expect(problems).toEqual([])
    } finally {
      await other.close()
    }
  })

  test(`NFR-04 ${adapter}: a page with no on:topic loads no topic.js and opens no stream; a navigation to one loads it`, async () => {
    problems = []
    page = await browser.newPage()
    const seen = streams(page)
    await page.goto(urls[adapter] + '/')
    await waitForText('#lazy-value', '1')
    await Bun.sleep(500)
    expect(seen).toEqual([])
    // A morph navigation brings the first element that listens.
    await page.click('#nav-orders')
    await page.waitForSelector('#orders-key')
    await waitStream(seen)
    expect(seen.some((u) => u.includes('/topic.js'))).toBe(true)
    await Bun.sleep(200)
    const value = await number('#orders-value')
    await publish('orders:1')
    await waitForText('#orders-value', String(value + 1), 1000)
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-22 ${adapter}: a stream that the server refused opens again after a wait, and the page pulls what it missed`, async () => {
    problems = []
    page = await browser.newPage()
    const sent: number[] = []
    // The first stream and the status request that follows get 503.
    await page.route('**/_gx/topics?*', async (route) => {
      sent.push(Date.now())
      if (sent.length <= 2) await route.fulfill({ status: 503, body: 'down' })
      else await route.continue()
    })
    await page.goto(urls[adapter] + '/orders/orders:3')
    const runs = await number('#orders-runs')
    await waitFor('the stream to open again', async () => sent.length >= 3, 8000)
    // The module waits 1 s before it opens the stream again.
    expect(sent[2] - sent[1]).toBeGreaterThanOrEqual(900)
    await waitForText('#orders-runs', String(runs + 1))
    await Bun.sleep(200)
    const value = await number('#orders-value')
    await publish('orders:3')
    await waitForText('#orders-value', String(value + 1))
    expect(problems.filter((p) => !p.includes('/_gx/topics'))).toEqual([])
  })

  test(`REQ-ACT-22 ${adapter}: a 403 of the stream makes the page pull one time and wait for new tokens`, async () => {
    problems = []
    page = await browser.newPage()
    let sent = 0
    await page.route('**/_gx/topics?*', async (route) => {
      sent++
      await route.fulfill({ status: 403, body: 'Forbidden' })
    })
    await page.goto(urls[adapter] + '/orders/orders:4')
    const runs = await number('#orders-runs')
    await waitForText('#orders-runs', String(runs + 1))
    await Bun.sleep(2500)
    // The stream and the status request; no stream again with the same
    // tokens.
    expect(sent).toBe(2)
    expect(await number('#orders-runs')).toBe(runs + 1)
    // New tokens on the page open the stream again.
    await page.unroute('**/_gx/topics?*')
    const seen = streams(page)
    await page.evaluate(() => {
      const el = document.querySelector('#orders')!
      const [key, , sig] = (el.getAttribute('data-gx-topic') ?? '').split('.')
      el.setAttribute('data-gx-topic', `${key}.1.${sig}`)
    })
    await waitStream(seen)
    expect(problems.filter((p) => !p.includes('/_gx/topics'))).toEqual([])
  })

  test(`REQ-RTE-12 ${adapter}: a morph navigation that the server redirects loads the page that answered in full, one time`, async () => {
    await open(adapter, '/')
    const docs = documents()
    await page.route('**/moved', (route) => route.fulfill({ status: 302, headers: { Location: '/about' } }))
    await page.evaluate(() => {
      const a = document.createElement('a')
      a.id = 'moved'
      a.href = '/moved#team'
      a.textContent = 'Moved'
      document.querySelector('#nav-about')!.after(a)
      ;(window as unknown as { stay: boolean }).stay = true
    })
    await page.click('#moved')
    await page.waitForSelector('#about')
    const url = new URL(page.url())
    expect(url.pathname + url.hash).toBe('/about#team')
    // The target can have a different layout: the page loads in full.
    expect(await page.evaluate(() => (window as unknown as { stay?: boolean }).stay)).toBeUndefined()
    expect(docs).toEqual(['/about'])
    expect(problems).toEqual([])
  })

  test(`REQ-RTE-12 ${adapter}: Back shows the kept copy of the page at once, then the answer of the server morphs it`, async () => {
    await open(adapter, '/')
    await stay()
    await page.click('#nav-about')
    await page.waitForSelector('#about')
    const answers = navAnswers('/')
    await page.route(
      (url) => url.pathname === '/',
      async (route) => {
        if (route.request().headers()['gx-nav']) await Bun.sleep(1500)
        await route.continue().catch(() => {})
      },
    )
    await page.goBack()
    await page.waitForSelector('#home', { timeout: 1000 })
    expect(answers.length).toBe(0)
    expect(await page.title()).toBe('Board')
    expect(await page.$('#about')).toBeNull()
    await waitFor('the answer of /', async () => answers.length === 1)
    await Bun.sleep(200)
    expect(await page.$('#home')).not.toBeNull()
    expect(new URL(page.url()).pathname).toBe('/')
    expect(await stayed()).toBe(true)
    expect(problems).toEqual([])
  })

  test(`REQ-RTE-12 ${adapter}: on:load runs one time after Back with a kept copy and after a refresh link`, async () => {
    await open(adapter, '/')
    await stay()
    const loads: string[] = []
    page.on('request', (r) => {
      if (new URL(r.url()).pathname === '/lazy') loads.push(r.method())
    })
    await page.click('#nav-about')
    await page.waitForSelector('#about')
    await page.goBack()
    await page.waitForSelector('#home')
    await waitForText('#lazy-value', '1')
    await Bun.sleep(500)
    expect(loads.length).toBe(1)
    expect(((await page.textContent('#lazy-value')) ?? '').trim()).toBe('1')
    await page.click('#nav-home')
    await waitFor('the second load', async () => loads.length === 2)
    await waitForText('#lazy-value', '1')
    await Bun.sleep(500)
    expect(loads.length).toBe(2)
    expect(((await page.textContent('#lazy-value')) ?? '').trim()).toBe('1')
    expect(await stayed()).toBe(true)
    expect(problems).toEqual([])
  })

  test(`REQ-RTE-12 ${adapter}: a morph navigation that changes the on:load action of a kept element runs it one time`, async () => {
    await open(adapter, '/items?page=1')
    await waitForText('#items-loaded', '1')
    await stay()
    const loads: string[] = []
    page.on('request', (r) => {
      const u = new URL(r.url())
      if (u.pathname === '/items/load') loads.push(u.searchParams.get('page') ?? '')
    })
    await page.click('#items-next')
    await waitForText('#items-loaded', '2')
    await Bun.sleep(500)
    expect(loads).toEqual(['2'])
    await page.click('#items-next')
    await waitForText('#items-loaded', '3')
    await Bun.sleep(500)
    expect(loads).toEqual(['2', '3'])
    expect(await stayed()).toBe(true)
    expect(problems).toEqual([])
  })

  test(`REQ-RTE-10 ${adapter}: a loader that panics in a morph navigation shows the 500 component in the slot, and the loader runs one time`, async () => {
    await open(adapter, '/')
    await stay()
    const docs = documents()
    const crashes = async (): Promise<number> => Number(await (await fetch(urls[adapter] + '/counts/crash')).text())
    const before = await crashes()
    await link('to-crash', '/crash')
    await page.click('#to-crash')
    await page.waitForSelector('main #server-error')
    await Bun.sleep(500)
    expect(await crashes()).toBe(before + 1)
    expect(new URL(page.url()).pathname).toBe('/crash')
    expect(await page.$('#nav-home')).not.toBeNull()
    expect(docs).toEqual([])
    expect(await stayed()).toBe(true)
    expect(problems).toEqual([`500 ${urls[adapter]}/crash`])
  })

  test(`REQ-RTE-12 ${adapter}: a slow page shows its pending view, then the page, then its deferred section, in one request`, async () => {
    await open(adapter, '/')
    await stay()
    const docs = documents()
    const answers = navAnswers('/slow')
    await link('to-slow', '/slow')
    await page.click('#to-slow')
    if (adapter === 'datastar') {
      // The pending view shows in the busy slot, and focus stays.
      await page.waitForSelector('[data-gx-slot][aria-busy="true"] #slow-pending')
      expect(await page.$('#slow')).toBeNull()
      await page.waitForSelector('#slow')
      expect(await page.$('#slow-pending')).toBeNull()
      expect(await page.$('[data-gx-slot][aria-busy]')).toBeNull()
      // The page is in with the fallback of its section.
      expect(await page.$('gx-await[aria-busy="true"] #note-wait')).not.toBeNull()
    } else {
      // htmx gets the whole page at once.
      await page.waitForSelector('#slow')
      expect(await page.$('#slow-pending')).toBeNull()
    }
    await waitFor('focus on the h1', async () => (await page.evaluate(() => document.activeElement?.id)) === 'slow')
    await waitForText('#note', 'Ready')
    expect(await page.$('gx-await[aria-busy]')).toBeNull()
    expect(await page.$('#note-wait')).toBeNull()
    // The late section does not take focus.
    expect(await page.evaluate(() => document.activeElement?.id)).toBe('slow')
    expect(new URL(page.url()).pathname).toBe('/slow')
    expect(answers.length).toBe(1)
    expect(docs).toEqual([])
    expect(await stayed()).toBe(true)
    expect(problems).toEqual([])
  })

  test(`REQ-RTE-12 ${adapter}: Back to a page whose answer is no-store waits for the network`, async () => {
    await open(adapter, '/')
    await stay()
    await link('to-nostore', '/nostore')
    await page.click('#to-nostore')
    await page.waitForSelector('#nostore')
    await page.click('#nav-about')
    await page.waitForSelector('#about')
    const answers = navAnswers('/nostore')
    await page.route('**/nostore', async (route) => {
      if (route.request().headers()['gx-nav']) await Bun.sleep(800)
      await route.continue().catch(() => {})
    })
    await page.goBack()
    await Bun.sleep(300)
    expect(await page.$('#about')).not.toBeNull()
    expect(await page.$('#nostore')).toBeNull()
    await page.waitForSelector('#nostore')
    expect(answers.length).toBe(1)
    expect(await stayed()).toBe(true)
    expect(problems).toEqual([])
  })

  test(`REQ-RTE-12 ${adapter}: a link to a page with a different root layout loads it with one document request`, async () => {
    await open(adapter, '/')
    await stay()
    const docs = documents()
    const answers = navAnswers('/plain')
    await link('to-plain', '/plain')
    await page.click('#to-plain')
    await page.waitForSelector('#plain-layout #plain')
    expect(docs).toEqual(['/plain'])
    expect(answers).toEqual([{ nav: 'full', length: '0' }])
    expect(await stayed()).toBeUndefined()
    expect(problems).toEqual([])
  })

  test(`REQ-RTE-12 ${adapter}: a link to a missing page shows the 404 component in the slot, and the layout stays`, async () => {
    await open(adapter, '/')
    await stay()
    const docs = documents()
    await link('to-gone', '/gone')
    await page.click('#to-gone')
    await page.waitForSelector('main #not-found')
    expect(new URL(page.url()).pathname).toBe('/gone')
    expect(await page.$('#nav-home')).not.toBeNull()
    expect(await page.$('#home')).toBeNull()
    expect(docs).toEqual([])
    expect(await stayed()).toBe(true)
    expect(problems).toEqual([`404 ${urls[adapter]}/gone`])
  })

  test(`REQ-RTE-12 ${adapter}: a navigation with no network keeps the page and shows an error toast`, async () => {
    await open(adapter, '/')
    await stay()
    await page.route('**/about', (route) => (route.request().headers()['gx-nav'] ? route.abort() : route.continue()))
    await page.click('#nav-about')
    await page.waitForSelector('[data-gx-toaster] #gx-toast-nav-failed')
    expect(new URL(page.url()).pathname).toBe('/')
    expect(await page.$('#home')).not.toBeNull()
    expect(await stayed()).toBe(true)
    expect(problems).toEqual([])
  })

  test(`REQ-RTE-12 ${adapter}: a link to the page of now refreshes it with one morph navigation`, async () => {
    await open(adapter, '/')
    await stay()
    const docs = documents()
    const answers = navAnswers('/')
    const length = await page.evaluate(() => history.length)
    await page.click('#nav-home')
    await waitFor('the answer of /', async () => answers.length === 1)
    await Bun.sleep(200)
    expect(answers.length).toBe(1)
    expect(docs).toEqual([])
    expect(await page.evaluate(() => history.length)).toBe(length)
    expect(await stayed()).toBe(true)
    expect(problems).toEqual([])
  })

  test(`REQ-RTE-12 ${adapter}: a GET form submits as a morph navigation`, async () => {
    await open(adapter, '/')
    await stay()
    const docs = documents()
    await page.evaluate(() => {
      const form = document.createElement('form')
      form.method = 'get'
      form.action = '/about'
      form.innerHTML = '<input name="q" value="gx nav"><button id="search-go" name="by" value="go">Go</button>'
      document.querySelector('#home')!.after(form)
    })
    await page.click('#search-go')
    await page.waitForSelector('#about')
    const url = new URL(page.url())
    expect(url.pathname + url.search).toBe('/about?q=gx+nav&by=go')
    expect(docs).toEqual([])
    expect(await stayed()).toBe(true)
    await page.goBack()
    await page.waitForSelector('#home')
    expect(problems).toEqual([])
  })

  test(`REQ-RTE-12 ${adapter}: the layout shows the new value of its loader after a navigation`, async () => {
    await open(adapter, '/')
    await stay()
    expect(((await page.textContent('#flag')) ?? '').trim()).toBe('on')
    await fetch(urls[adapter] + '/flag/off', { method: 'POST' })
    try {
      await page.click('#nav-about')
      await page.waitForSelector('#about')
      await waitForText('#flag', 'off')
      expect(await stayed()).toBe(true)
    } finally {
      await fetch(urls[adapter] + '/flag/on', { method: 'POST' })
    }
    expect(problems).toEqual([])
  })

  test(`REQ-ACT-09 ${adapter}: a hand-written action that answers HTML keeps the swap of the adapter`, async () => {
    await open(adapter, '/')
    await page.route('**/hand*', (route) =>
      route.fulfill({ status: 200, contentType: 'text/html', body: '<p id="hand">patched</p>' }),
    )
    await page.evaluate((adapter) => {
      const p = document.createElement('p')
      p.id = 'hand'
      p.textContent = 'old'
      const b = document.createElement('button')
      b.id = 'hand-button'
      b.textContent = 'Hand'
      if (adapter === 'datastar') b.setAttribute('data-on:click', "@get('/hand')")
      else {
        b.setAttribute('hx-get', '/hand')
        b.setAttribute('hx-target', '#hand')
        b.setAttribute('hx-swap', 'outerHTML')
      }
      document.querySelector('#home')!.after(p, b)
      ;(window as unknown as { htmx?: { process(el: Element): void } }).htmx?.process(b)
      ;(window as unknown as { stay: boolean }).stay = true
    }, adapter)
    await page.click('#hand-button')
    await waitForText('#hand', 'patched')
    expect(new URL(page.url()).pathname).toBe('/')
    expect(await page.evaluate(() => (window as unknown as { stay?: boolean }).stay)).toBe(true)
    expect(problems).toEqual([])
  })
  // modal reports whether the dialog is modal, and inc shows that the rest
  // of the page takes a click: a modal dialog makes it inert.
  const modal = (id: string): Promise<boolean> => page.evaluate((id) => document.getElementById(id)!.matches(':modal'), id)
  async function takesClicks(): Promise<void> {
    const before = await number('#inc-value')
    await page.click('#inc', { timeout: 2000 })
    await waitForText('#inc-value', String(before + 1))
  }

  test(`REQ-AUT-09 ${adapter}: a typed field on the registry input renders one name and one id, and the form sends it`, async () => {
    const html = await (await fetch(urls[adapter] + '/halt')).text()
    const tag = html.match(/<input[^>]*data-slot="input"[^>]*>/)?.[0] ?? ''
    expect(tag.match(/ name="/g)?.length).toBe(1)
    expect(tag.match(/ id="/g)?.length).toBe(1)
    expect(tag).toContain('name="email"')
    await open(adapter, '/halt')
    await page.click('#halt-open')
    await waitFor('the open dialog', () => modal('halt-dialog'))
    await page.addScriptTag({ content: axeSource })
    const label = await page.evaluate(async () => {
      const axe = (window as unknown as { axe: { run: (ctx: unknown, opts: unknown) => Promise<{ violations: { id: string }[] }> } }).axe
      const result = await axe.run('#halt-dialog', { runOnly: ['label', 'duplicate-id-active', 'duplicate-id'] })
      return result.violations.map((v) => v.id)
    })
    expect(label).toEqual([])
    await page.fill('#halt-dialog input[type="email"]', 'robin@example.com')
    await page.click('#halt-submit')
    await waitForText('#halt-email', 'robin@example.com')
    expect(problems).toEqual([])
  })

  test(`REQ-REG-07 ${adapter}: a confirm dialog with a form submit and data-gx-close="success" runs the handler and closes`, async () => {
    await open(adapter, '/halt')
    const before = await number('#halts')
    await page.click('#halt-open')
    await waitFor('the open dialog', () => modal('halt-dialog'))
    // A rule failure keeps the dialog open and shows the error.
    await page.fill('#halt-dialog input[type="email"]', 'robin')
    await page.click('#halt-submit')
    await waitFor('the field error', async () => ((await page.textContent('#halt-dialog [role="alert"]')) ?? '').trim() !== '')
    await Bun.sleep(200)
    expect(await modal('halt-dialog')).toBe(true)
    expect(await number('#halts')).toBe(before)
    // A valid submit runs the handler and closes the dialog.
    await page.fill('#halt-dialog input[type="email"]', 'robin@example.com')
    await page.click('#halt-submit')
    await waitForText('#halts', String(before + 1))
    await waitFor('the closed dialog', async () => !(await modal('halt-dialog')))
    expect(await page.evaluate(() => (document.getElementById('halt-dialog') as HTMLDialogElement).open)).toBe(false)
    await takesClicks()
    expect(problems).toEqual([])
  })

  test(`REQ-REG-07 ${adapter}: an on: action with data-gx-close="success" closes its dialog on success only`, async () => {
    await open(adapter, '/halt')
    const before = await number('#stops')
    await page.click('#stop-open')
    await waitFor('the open dialog', () => modal('stop-dialog'))
    // A handler error shows a toast, and the dialog stays open.
    await page.click('#stop-fail')
    await page.waitForSelector('#gx-toaster [data-gx-toast][data-kind="error"]')
    await Bun.sleep(200)
    expect(await modal('stop-dialog')).toBe(true)
    await page.click('#stop-confirm')
    await waitForText('#stops', String(before + 1))
    await waitFor('the closed dialog', async () => !(await modal('stop-dialog')))
    await takesClicks()
    expect(problems).toEqual([])
  })

  test(`REQ-REG-07 ${adapter}: a patch of the element that holds an open modal dialog, with the dialog closed, leaves the page usable`, async () => {
    await open(adapter, '/halt')
    const before = await number('#shuts')
    await page.click('#shut-open')
    await waitFor('the open dialog', () => modal('shut-dialog'))
    await page.click('#shut-confirm')
    await waitForText('#shuts', String(before + 1))
    expect(await modal('shut-dialog')).toBe(false)
    expect(await page.evaluate(() => (document.getElementById('shut-dialog') as HTMLDialogElement).open)).toBe(false)
    await takesClicks()
    // A dialog with no id closes too: its position below the section is
    // the same in the new content.
    const plain = () => page.evaluate(() => document.querySelector('#halt-control dialog:not([id])')!.matches(':modal'))
    await page.evaluate(() => (document.querySelector('#halt-control dialog:not([id])') as HTMLDialogElement).showModal())
    expect(await plain()).toBe(true)
    await page.click('#plain-confirm')
    await waitForText('#shuts', String(before + 2))
    expect(await plain()).toBe(false)
    await takesClicks()
    expect(problems).toEqual([])
  })

  test(`REQ-FRM-03 ${adapter}: three forms of a route type with a key field have their own ids, and a failed submit shows the error on its row`, async () => {
    await open(adapter, '/sessions')
    await page.addScriptTag({ content: axeSource })
    const violations = await page.evaluate(async () => {
      const axe = (window as unknown as { axe: { run: (ctx: unknown, opts: unknown) => Promise<{ violations: { id: string }[] }> } }).axe
      const result = await axe.run('#rows', { runOnly: ['label', 'duplicate-id-active', 'duplicate-id'] })
      return result.violations.map((v) => v.id)
    })
    expect(violations).toEqual([])
    expect(await page.locator('form[data-gx-form="revoke"]').count()).toBe(3)
    await page.click('#revoke-form-b button[type="submit"]')
    await waitFor('the error of row b', async () => ((await page.textContent('#revoke-b-code-error')) ?? '').trim() !== '')
    expect(await page.getAttribute('#revoke-b-code', 'aria-invalid')).toBe('true')
    for (const row of ['a', 'c']) {
      expect(((await page.textContent(`#revoke-${row}-code-error`)) ?? '').trim()).toBe('')
      expect(await page.getAttribute(`#revoke-${row}-code`, 'aria-invalid')).toBeNull()
    }
    expect(problems).toEqual([])
  })

  test(`REQ-FRM-05 ${adapter}: a submit sends the name and value of its button, with JavaScript and without`, async () => {
    await open(adapter, '/op')
    await page.click('#op-delete')
    await waitForText('#op-got', 'delete')
    await page.click('#op-save')
    await waitForText('#op-got', 'save')
    expect(problems).toEqual([])
    const plain = await browser.newContext({ javaScriptEnabled: false })
    try {
      const p = await plain.newPage()
      await p.goto(urls[adapter] + '/op')
      await Promise.all([p.waitForURL(/got=delete/), p.click('#op-delete')])
      expect(((await p.textContent('#op-got')) ?? '').trim()).toBe('delete')
    } finally {
      await plain.close()
    }
  })

  test(`REQ-FRM-03 ${adapter}: a failed sign-in writes no password into the page or the answer`, async () => {
    await open(adapter, '/login')
    await page.fill('#login-password', 'hunter2')
    await page.fill('#login-code', '9')
    const answer = page.waitForResponse((r) => r.url().endsWith('/login') && r.request().method() === 'POST')
    await page.click('#login-submit')
    expect(await (await answer).text()).not.toContain('hunter2')
    await waitFor('the code error', async () => ((await page.textContent('#login-code-error')) ?? '').trim() !== '')
    expect(await page.getAttribute('#login-password', 'value')).toBeNull()
    expect(await page.getAttribute('#login-code', 'value')).toBe('9')
    expect(problems).toEqual([])
  })

  test(`REQ-FRM-05 ${adapter}: a form handler that panics runs one time, the page does not load again and an error toast shows`, async () => {
    await open(adapter, '/boom')
    const before = Number(await (await fetch(urls[adapter] + '/booms')).text())
    await page.evaluate(() => {
      ;(window as unknown as { stay: number }).stay = 1
    })
    await page.click('#boom-submit')
    await page.waitForSelector('#gx-toaster [data-gx-toast][data-kind="error"]')
    expect((await page.textContent('#gx-toaster')) ?? '').toContain('The form was not sent.')
    await Bun.sleep(300)
    expect(await page.evaluate(() => (window as unknown as { stay?: number }).stay)).toBe(1)
    expect(Number(await (await fetch(urls[adapter] + '/booms')).text())).toBe(before + 1)
    expect(problems.filter((p) => !p.includes('/boom'))).toEqual([])
  })

  test(`REQ-FRM-05 ${adapter}: a failed submit on a page with no toaster shows the error toast in a polite live region`, async () => {
    await open(adapter, '/plain/boom')
    expect(await page.$('[data-gx-toaster]')).toBeNull()
    await page.click('#boom-submit')
    await page.waitForSelector('[data-gx-toaster][aria-live="polite"] [data-gx-toast][data-kind="error"]')
    expect((await page.textContent('[data-gx-toaster]')) ?? '').toContain('The form was not sent.')
    expect(await page.isVisible('[data-gx-toaster] [data-gx-toast]')).toBe(true)
    // The core loads the toast module for the new region.
    await waitFor('the toast module', () => page.evaluate(() => performance.getEntriesByType('resource').some((e) => e.name.includes('/toast.js'))))
    expect(problems.filter((p) => !p.includes('/boom'))).toEqual([])
  })

  test(`REQ-REG-07 ${adapter}: a morph navigation from a page with no tabs and no dialog brings tabs and a dialog that work`, async () => {
    await open(adapter, '/about')
    const scripts = (): Promise<string[]> => page.$$eval('script[src]', (els) => els.map((el) => el.getAttribute('src') ?? ''))
    expect((await scripts()).some((src) => src.includes('/tabs.js') || src.includes('/behavior.js'))).toBe(false)
    await page.evaluate(() => {
      ;(window as unknown as { stay: number }).stay = 1
    })
    await page.click('#to-panes')
    await page.waitForSelector('#panes')
    const two = page.locator('[role="tab"]', { hasText: 'Two' })
    await waitFor('the tabs module', async () => {
      await two.click()
      return (await two.getAttribute('aria-selected')) === 'true'
    })
    expect(await page.isVisible('text=The second pane.')).toBe(true)
    expect(await page.isVisible('text=The first pane.')).toBe(false)
    await page.click('#panes-open')
    await waitFor('the open dialog', () => page.evaluate(() => (document.getElementById('panes-dialog') as HTMLDialogElement).open))
    // No reload: the navigation kept the page.
    expect(await page.evaluate(() => (window as unknown as { stay?: number }).stay)).toBe(1)
    expect(problems).toEqual([])
  })

  // hide makes the page hidden or visible, as a switch of the browser tab
  // does.
  const hide = (hidden: boolean): Promise<void> =>
    page.evaluate((h) => {
      Object.defineProperty(document, 'hidden', { configurable: true, get: () => h })
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => (h ? 'hidden' : 'visible') })
      document.dispatchEvent(new Event('visibilitychange'))
    }, hidden)

  test(`REQ-ACT-11 ${adapter}: a poll sends no request while the page is hidden, and one at once when it shows`, async () => {
    await open(adapter, '/poll')
    const sent: number[] = []
    page.on('request', (r) => {
      if (r.url().includes('/poll/fresh')) sent.push(Date.now())
    })
    await waitFor('the first poll', async () => sent.length >= 1)
    await hide(true)
    await Bun.sleep(200)
    const hidden = sent.length
    await Bun.sleep(2500)
    expect(sent.length).toBe(hidden)
    const shown = Date.now()
    await hide(false)
    await waitFor('the poll after the page shows', async () => sent.length > hidden, 400)
    expect(sent[hidden] - shown).toBeLessThan(400)
    expect(problems).toEqual([])
  }, 15000)

  test(`REQ-ACT-11 ${adapter}: each poll of a handler slower than its period completes`, async () => {
    await open(adapter, '/poll')
    const start = await number('#slow-runs')
    await waitFor('two slow polls', async () => (await number('#slow-runs')) >= start + 2, 4000)
    expect(problems).toEqual([])
  }, 10000)

  test(`REQ-ACT-16 ${adapter}: a GET poll that calls c.Update answers with the one fragment that changed`, async () => {
    await open(adapter, '/poll')
    const res = await page.waitForResponse((r) => r.url().includes('/poll/fresh'))
    const sent = res.request().headers()['gx-fragments'] ?? ''
    expect(sent).toContain('pollPart-runs=')
    expect(sent).toContain('pollPart-note=')
    const body = await res.text()
    expect(body).toContain('id="pollPart-runs"')
    expect(body).not.toContain('pollPart-note')
    expect(problems).toEqual([])
  })

}
