// Action answers and signal scoping, driven in a real browser (M4).
import { afterAll, afterEach, beforeAll, beforeEach, expect, test } from 'bun:test'
import { type Browser, type Page } from 'playwright-core'
import { launchBrowser, startShop, type Shop } from './harness'

let shop: Shop
let browser: Browser
let page: Page

beforeAll(async () => {
  shop = await startShop()
  browser = await launchBrowser()
}, 180000)

afterAll(async () => {
  // Let pending CDP preview callbacks drain before the browser goes away;
  // playwright-core can otherwise report a dropped handle while it closes.
  await Bun.sleep(300)
  await Bun.sleep(100)
  shop?.stop()
})

beforeEach(async () => {
  page = await browser.newPage()
  await page.goto(shop.url + '/')
  await page.waitForSelector('[data-gx-instance="cart.Cart.alpha"]')
})

afterEach(async () => {
  try {
    await page?.close()
  } catch {
    // already closed
  }
})

async function clickCart(label: string, button: string): Promise<void> {
  await page.click(`[data-label="${label}"] button:text-is("${button}")`)
}

async function total(label: string): Promise<string> {
  return (await page.textContent(`[data-label="${label}"] span[id^="cart-total"]`)) ?? ''
}

// waitForText polls a selector until its text contains want.
async function waitForText(selector: string, want: string, timeout = 5000): Promise<string> {
  const deadline = Date.now() + timeout
  let last = ''
  for (;;) {
    last = (await page.textContent(selector)) ?? ''
    if (last.includes(want)) return last
    if (Date.now() > deadline) throw new Error(`timeout: ${selector} = ${JSON.stringify(last)}, want ${JSON.stringify(want)}`)
    await Bun.sleep(50)
  }
}

// waitForValue polls an input until it holds want.
async function waitForValue(selector: string, want: string, timeout = 5000): Promise<void> {
  const deadline = Date.now() + timeout
  let last = ''
  for (;;) {
    last = await page.inputValue(selector)
    if (last === want) return
    if (Date.now() > deadline) throw new Error(`timeout: ${selector} = ${last}, want ${want}`)
    await Bun.sleep(50)
  }
}

test('REQ-ACT-01 patch answer morphs one instance', async () => {
  expect(await total('Alpha')).toBe('1')
  await clickCart('Alpha', 'Add')
  await waitForText('[data-label="Alpha"] span[id^="cart-total"]', '10')
  expect(await total('Beta')).toBe('2')
})

test('REQ-ACT-14 patching one instance leaves the other alone', async () => {
  await clickCart('Beta', 'Add')
  await waitForText('[data-label="Beta"] span[id^="cart-total"]', '10')
  expect(await total('Alpha')).toBe('1')
})

test('REQ-ACT-05 set signals updates the invoking input', async () => {
  const input = '[data-label="Alpha"] input[type="number"]'
  await clickCart('Alpha', 'Set 2')
  await waitForValue(input, '2')
  // The other instance keeps its own Qty (REQ-ACT-06).
  expect(await page.inputValue('[data-label="Beta"] input[type="number"]')).toBe('1')
})

test('REQ-ACT-06 signal edits stay in one instance', async () => {
  const alpha = '[data-label="Alpha"] input[type="number"]'
  await page.fill(alpha, '7')
  await page.focus(alpha)
  await page.keyboard.press('Tab')
  await Bun.sleep(200)
  expect(await page.inputValue(alpha)).toBe('7')
  expect(await page.inputValue('[data-label="Beta"] input[type="number"]')).toBe('1')
})

test('REQ-ACT-01 redirect answer navigates', async () => {
  await clickCart('Alpha', 'Go')
  await page.waitForURL(shop.url + '/', { timeout: 5000 })
  expect(await total('Alpha')).toBe('1')
})

test('REQ-ACT-01 toast answer shows a toast', async () => {
  await clickCart('Alpha', 'Toast')
  await waitForText('#gx-toaster', 'Saved')
})

test('REQ-REG-11 a toast lands in the toaster region as a status node', async () => {
  await clickCart('Alpha', 'Toast')
  await waitForText('#gx-toaster', 'Saved')
  const toast = page.locator('#gx-toaster [data-gx-toast]')
  expect(await toast.getAttribute('role')).toBe('status')
  expect((await toast.textContent())?.trim()).toBe('Saved')
})

test('REQ-ACT-01 no-patch answer keeps the page', async () => {
  await clickCart('Alpha', 'Nothing')
  await Bun.sleep(300)
  expect(await total('Alpha')).toBe('1')
  expect(await page.textContent('#gx-toaster')).toBe('')
})

test('REQ-ACT-10 handler error shows a toast', async () => {
  await clickCart('Alpha', 'Fail')
  await waitForText('#gx-toaster', 'demo action failed')
})

// clickDemo clicks one button of the toast demo row.
async function clickDemo(button: string): Promise<void> {
  await page.click(`[data-toast-demo] button:text-is("${button}")`)
}

// toastKinds returns the kind of every toast in the toaster, in DOM order.
function toastKinds(): Promise<(string | null)[]> {
  return page.locator('#gx-toaster [data-gx-toast]').evaluateAll((els) => els.map((el) => el.getAttribute('data-kind')))
}

test('REQ-REG-11 a failed action shows an alert toast of the error kind', async () => {
  await clickCart('Alpha', 'Fail')
  await waitForText('#gx-toaster', 'demo action failed')
  const toast = page.locator('#gx-toaster [data-gx-toast]')
  expect(await toast.getAttribute('role')).toBe('alert')
  expect(await toast.getAttribute('data-kind')).toBe('error')
})

test('REQ-REG-11 a toast with the ID of an earlier toast replaces it in place', async () => {
  await clickDemo('Start upload')
  await waitForText('#gx-toaster', 'Uploading the file')
  await clickDemo('Default')
  await waitForText('#gx-toaster', 'Event created')
  expect(await toastKinds()).toEqual(['loading', 'default'])
  await clickDemo('Finish upload')
  await waitForText('#gx-toaster', 'File uploaded')
  expect(await toastKinds()).toEqual(['success', 'default'])
  expect(await page.textContent('#gx-toaster')).not.toContain('Uploading the file')
})

test('REQ-REG-11 a toast leaves after its duration and waits while the pointer is over it', async () => {
  await clickDemo('Success')
  const toast = page.locator('#gx-toaster [data-gx-toast]')
  await toast.waitFor()
  await toast.hover()
  // The duration is 4 s. The toast stays past it under the pointer.
  await Bun.sleep(4600)
  expect(await toast.count()).toBe(1)
  expect(await toast.getAttribute('data-closing')).toBeNull()
  await page.mouse.move(5, 5)
  await toast.waitFor({ state: 'detached', timeout: 6000 })
}, 20000)

test('REQ-ACT-11 a visible action fills the lazy slot', async () => {
  await page.evaluate(() => {
    document.querySelector('#lazy-slot')?.scrollIntoView({ block: 'center' })
  })
  await waitForText('#lazy-slot', 'loaded')
})

test('REQ-ACT-12 a patch inside a view transition lands', async () => {
  await page.addInitScript(() => {
    // Count startViewTransition calls (REQ-ACT-12).
    ;(window as unknown as { __vt: number }).__vt = 0
    const original = document.startViewTransition?.bind(document)
    if (original) {
      document.startViewTransition = ((...args: Parameters<typeof original>) => {
        ;(window as unknown as { __vt: number }).__vt++
        return original(...args)
      }) as typeof original
    }
  })
  await page.reload()
  await page.waitForSelector('[data-gx-instance="cart.Cart.alpha"]')
  await page.click('button:text-is("Transition")')
  await waitForText('#transition-target', 'done')
  const calls = await page.evaluate(() => (window as unknown as { __vt: number }).__vt)
  expect(calls).toBeGreaterThan(0)
})

test('REQ-ACT-06 the dev runtime reports a duplicate signal scope', async () => {
  const errors: string[] = []
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(m.text())
  })
  await page.goto(shop.url + '/')
  await page.waitForSelector('[data-gx-instance="cart.Cart.alpha"]')
  await page.evaluate(() => {
    const meta = document.createElement('meta')
    meta.name = 'gx-dev'
    meta.content = '1'
    document.head.append(meta)
    for (let i = 0; i < 2; i++) {
      const el = document.createElement('div')
      el.setAttribute('data-gx-instance', 'cart.Cart.dup')
      document.body.append(el)
    }
  })
  const deadline = Date.now() + 3000
  while (!errors.some((e) => e.includes('share the scope')) && Date.now() < deadline) {
    await Bun.sleep(50)
  }
  expect(errors.join('\n')).toContain('share the scope')
})

test('REQ-RTE-12 a partial navigation keeps the layout DOM node', async () => {
  await page.evaluate(() => {
    ;(document.querySelector('header') as unknown as { __keep: number }).__keep = 1
  })
  await page.click('a:text-is("About")')
  await page.waitForFunction(() => document.title === 'Gx shop about', undefined, { timeout: 5000 })
  expect(await page.evaluate(() => new URL(location.href).pathname)).toBe('/about')
  expect(
    await page.evaluate(
      () => (document.querySelector('header') as unknown as { __keep?: number }).__keep === 1,
    ),
  ).toBe(true)
  // Back and forward restore the pages (REQ-RTE-12).
  await page.goBack()
  await page.waitForFunction(() => document.title === 'Gx shop home', undefined, { timeout: 5000 })
  // The lazy slot's state depends on when the visible observer runs, so the
  // restored page is checked by its own content instead.
  expect(await page.evaluate(() => new URL(location.href).pathname)).toBe('/')
  expect(await page.textContent('h1')).toBe('Two carts')
  await page.goForward()
  await page.waitForFunction(() => document.title === 'Gx shop about', undefined, { timeout: 5000 })
  expect(await page.evaluate(() => new URL(location.href).pathname)).toBe('/about')
})

test('REQ-RTE-12 a morph navigation from a link in an open dialog or popover closes it', async () => {
  // A menu in the layout, outside the slot: a modal dialog with a link, and
  // a popover with a link.
  await page.evaluate(() => {
    const header = document.querySelector('header')!
    header.insertAdjacentHTML(
      'beforeend',
      '<dialog id="menu"><a href="/about">About in the menu</a></dialog><div id="pop" popover><a href="/">Home in the popover</a></div>',
    )
    ;(document.getElementById('menu') as HTMLDialogElement).showModal()
  })
  await page.click('a:text-is("About in the menu")')
  await page.waitForFunction(() => document.title === 'Gx shop about', undefined, { timeout: 5000 })
  expect(await page.evaluate(() => (document.getElementById('menu') as HTMLDialogElement).open)).toBe(false)
  await page.evaluate(() => document.getElementById('pop')!.showPopover())
  await page.click('a:text-is("Home in the popover")')
  await page.waitForFunction(() => document.title === 'Gx shop home', undefined, { timeout: 5000 })
  expect(await page.evaluate(() => document.getElementById('pop')!.matches(':popover-open'))).toBe(false)
})

test('REQ-RTE-13 the active link moves after a partial navigation', async () => {
  expect(await page.getAttribute('a:text-is("Home")', 'aria-current')).toBe('page')
  await page.click('a:text-is("About")')
  await page.waitForFunction(() => document.title === 'Gx shop about', undefined, { timeout: 5000 })
  expect(await page.getAttribute('a:text-is("About")', 'aria-current')).toBe('page')
  expect(await page.getAttribute('a:text-is("Home")', 'aria-current')).toBeNull()
})

// A same-origin link that redirects to a different origin makes fetch throw
// (CORS), as a network failure does. A second request that does not follow
// the redirect tells the two apart, and the browser loads the link.
test('REQ-RTE-12 a navigation that redirects to a different origin loads the link in full', async () => {
  const other = Bun.serve({
    hostname: '127.0.0.1',
    port: 0,
    fetch: () => new Response('<title>Other origin</title><h1>Other</h1>', { headers: { 'Content-Type': 'text/html' } }),
  })
  try {
    const to = `http://127.0.0.1:${other.port}/about`
    await page.route(
      (url) => url.origin === shop.url && url.pathname === '/about',
      (route) => route.fulfill({ status: 302, headers: { Location: to } }),
    )
    await page.click('a:text-is("About")')
    await page.waitForFunction(() => document.title === 'Other origin', undefined, { timeout: 5000 })
    expect(await page.evaluate(() => location.href)).toBe(to)
  } finally {
    other.stop(true)
  }
})

// A slow navigation marks the link and the document busy until the new page
// is in.
test('REQ-RTE-12 a navigation in flight marks the link and the document busy', async () => {
  await page.route('**/about', async (route) => {
    if (route.request().headers()['gx-nav']) await Bun.sleep(800)
    await route.continue()
  })
  await page.click('a:text-is("About")')
  await page.waitForSelector('html[aria-busy="true"]', { timeout: 2000 })
  expect(await page.getAttribute('a:text-is("About")', 'aria-busy')).toBe('true')
  await page.waitForFunction(() => document.title === 'Gx shop about', undefined, { timeout: 5000 })
  await page.waitForFunction(() => !document.querySelector('[aria-busy]'), undefined, { timeout: 2000 })
})

// Two navigations in a row: the answer of the first is slow. Only the newest
// navigation applies its answer and pushes its URL (issue 14).
test('REQ-RTE-12 a slow earlier navigation never replaces a newer page', async () => {
  await page.route('**/about', async (route) => {
    if (route.request().headers()['gx-nav']) await Bun.sleep(1500)
    await route.continue().catch(() => {})
  })
  await page.click('a:text-is("About")')
  await page.click('a:text-is("Sign up")')
  await page.waitForFunction(() => document.title === 'Gx shop signup', undefined, { timeout: 5000 })
  await Bun.sleep(2000)
  expect(await page.title()).toBe('Gx shop signup')
  expect(await page.evaluate(() => location.pathname)).toBe('/signup')
  // The slow navigation pushed no entry: Back goes to the first page.
  await page.goBack()
  await page.waitForFunction(() => document.title === 'Gx shop home', undefined, { timeout: 5000 })
  expect(await page.evaluate(() => location.pathname)).toBe('/')
})

// tall makes every page of the layout long, so it can scroll. The style is
// in the head, and a morph navigation keeps the head.
async function tall(): Promise<void> {
  await page.addStyleTag({ content: 'main { min-height: 6000px } #hero { margin-top: 3000px }' })
}

// visit clicks a link with no scroll of its own, as a user who scrolled to a
// link does.
async function visit(selector: string): Promise<void> {
  await page.evaluate((s) => (document.querySelector(s) as HTMLElement).click(), selector)
}

test('REQ-RTE-12 Back restores the scroll position of the page', async () => {
  await tall()
  await page.evaluate(() => window.scrollTo(0, 1500))
  await page.waitForFunction(() => window.scrollY === 1500)
  await visit('nav a[href="/about"]')
  await page.waitForFunction(() => document.title === 'Gx shop about', undefined, { timeout: 5000 })
  expect(await page.evaluate(() => window.scrollY)).toBe(0)
  await page.goBack()
  await page.waitForFunction(() => document.title === 'Gx shop home', undefined, { timeout: 5000 })
  await page.waitForFunction(() => window.scrollY === 1500, undefined, { timeout: 2000 })
})

test('REQ-RTE-12 a link with a hash scrolls to its element', async () => {
  await tall()
  await page.evaluate(() => {
    const a = document.createElement('a')
    a.id = 'to-hero'
    a.href = '/about#hero'
    a.textContent = 'To the hero'
    document.querySelector('main')?.prepend(a)
  })
  await visit('#to-hero')
  await page.waitForFunction(() => document.title === 'Gx shop about', undefined, { timeout: 5000 })
  expect(await page.evaluate(() => location.hash)).toBe('#hero')
  await page.waitForFunction(() => window.scrollY > 2500, undefined, { timeout: 2000 })
  const top = await page.evaluate(() => document.getElementById('hero')?.getBoundingClientRect().top ?? -1)
  expect(Math.abs(top)).toBeLessThan(2)
})

test('REQ-RTE-12 a navigation moves focus to the h1 and announces the title', async () => {
  await page.focus('nav a[href="/about"]')
  await page.keyboard.press('Enter')
  await page.waitForFunction(() => document.title === 'Gx shop about', undefined, { timeout: 5000 })
  await page.waitForFunction(() => document.activeElement?.tagName === 'H1', undefined, { timeout: 2000 })
  expect(await page.evaluate(() => document.activeElement?.textContent)).toBe('About')
  expect(await page.getAttribute('h1', 'tabindex')).toBe('-1')
  expect(await page.getAttribute('[data-gx-announcer]', 'aria-live')).toBe('polite')
  expect(await page.textContent('[data-gx-announcer]')).toBe('Gx shop about')
})

// A hover prefetches the page; the click then uses the kept answer and sends
// no request (issue 16).
test('REQ-RTE-12 a hover prefetch makes the click send no request', async () => {
  const sent: { prefetch: boolean }[] = []
  page.on('request', (req) => {
    const h = req.headers()
    if (h['gx-nav']) sent.push({ prefetch: h['gx-prefetch'] === '1' })
  })
  await page.evaluate(() => {
    const a = document.createElement('a')
    a.id = 'prefetch-about'
    a.href = '/about'
    a.textContent = 'About, prefetched'
    a.setAttribute('data-gx-prefetch', 'hover')
    document.querySelector('main')?.prepend(a)
  })
  await page.hover('#prefetch-about')
  const deadline = Date.now() + 3000
  while (sent.length === 0 && Date.now() < deadline) await Bun.sleep(50)
  expect(sent).toEqual([{ prefetch: true }])
  await Bun.sleep(300)
  await page.click('#prefetch-about')
  await page.waitForFunction(() => document.title === 'Gx shop about', undefined, { timeout: 5000 })
  expect(await page.evaluate(() => location.pathname)).toBe('/about')
  expect(sent).toEqual([{ prefetch: true }])
})

test('REQ-RTE-12 JS off keeps navigation links plain', async () => {
  const context = await browser.newContext({ javaScriptEnabled: false })
  const plain = await context.newPage()
  await plain.goto(shop.url + '/')
  await plain.click('a:text-is("About")')
  await plain.waitForURL('**/about')
  expect(await plain.title()).toBe('Gx shop about')
  await context.close()
})


test('REQ-RTE-11 the runtime merges head links by rel and href, and a canonical by rel', async () => {
  const merge = (links: unknown[]) =>
    page.evaluate(
      (l) => (globalThis as unknown as { __gx: { mergeHead: (p: string) => void } }).__gx.mergeHead(JSON.stringify({ links: l })),
      links,
    )
  const font = (href: string) => ({ rel: 'preload', href, as: 'font', type: 'font/woff2', crossOrigin: 'anonymous' })
  await merge([font('/fonts/a.woff2'), { rel: 'canonical', href: '/a' }])
  await merge([font('/fonts/b.woff2'), font('/fonts/a.woff2'), { rel: 'canonical', href: '/b' }])
  const links = await page.evaluate(() =>
    [...document.head.querySelectorAll('link[rel="preload"],link[rel="canonical"]')].map((l) =>
      ['rel', 'href', 'as', 'type', 'crossorigin'].map((k) => l.getAttribute(k)).join(' '),
    ),
  )
  expect(links).toEqual([
    'preload /fonts/a.woff2 font font/woff2 anonymous',
    'canonical /b   ',
    'preload /fonts/b.woff2 font font/woff2 anonymous',
  ])
})
