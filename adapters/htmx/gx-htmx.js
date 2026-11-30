// The Gx glue of the htmx adapter (REQ-ACT-09). htmx.js and idiomorph.js
// load before this file. The glue sets the htmx options that Gx needs, adds
// the swap styles of the Gx patch modes and applies the answers that the Gx
// runtime fetches itself: a form, live validation and a navigation.
(function () {
  'use strict'
  var htmx = window.htmx
  var Idiomorph = window.Idiomorph
  if (!htmx || !Idiomorph) return

  // A strict CSP has no unsafe-eval and no inline style (SI-11).
  htmx.config.allowEval = false
  htmx.config.includeIndicatorStyles = false
  // An answer with an error status holds patches too: the toast of a failed
  // action (REQ-ACT-10).
  htmx.config.responseHandling = [
    { code: '204', swap: false },
    { code: '.*', swap: true },
  ]

  // An answer of the adapter names itself. An error answer from a different
  // source, for example the 403 of the CSRF check or the error page of a
  // proxy, holds no patches: its body does not go into the element of the
  // request (REQ-ACT-10).
  document.addEventListener('htmx:beforeSwap', function (e) {
    var xhr = e.detail.xhr
    if (xhr && xhr.status >= 400 && xhr.getResponseHeader('Gx-Answer') !== 'patches') e.detail.shouldSwap = false
  })

  // An answer that is a page and not patches loads in full: the request
  // followed a redirect, for example of a middleware to a sign-in page, or
  // the answer is HTML that the adapter did not write (REQ-ACT-09). The rule
  // is for an element that Gx wrote: an on: action (data-gx-action) and the
  // action of a toast. A hand-written hx- element keeps the swap of htmx.
  document.addEventListener('htmx:beforeSwap', function (e) {
    var xhr = e.detail.xhr
    var elt = e.detail.elt
    if (!elt || !elt.matches || !elt.matches('[data-gx-action],[data-gx-toast] [data-gx-close]')) return
    if (!xhr || xhr.status >= 300 || xhr.getResponseHeader('Gx-Answer') === 'patches') return
    var info = e.detail.pathInfo
    var sent = new URL(info.finalRequestPath || info.requestPath, location.href).href
    var html = (xhr.getResponseHeader('Content-Type') || '').indexOf('text/html') >= 0
    if (xhr.responseURL !== sent || html) {
      e.detail.shouldSwap = false
      location.href = xhr.responseURL
    }
  })

  // A poll, an element with data-gx-tick, skips a tick while the page is
  // hidden. hx-sync drops a tick while the request of the last tick is
  // open, and the core runtime dispatches gx-tick on the element when the
  // page shows again (REQ-ACT-11).
  document.addEventListener('htmx:beforeRequest', function (e) {
    if (document.hidden && e.detail.elt.hasAttribute('data-gx-tick')) e.preventDefault()
  })

  // The element of an on: action of a user event carries data-gx-busy: it
  // gets aria-busy after 100 ms while its request is in flight
  // (REQ-ACT-08).
  var marks = new Map()
  document.addEventListener('htmx:beforeRequest', function (e) {
    var el = e.detail.elt
    if (!el.hasAttribute('data-gx-busy') || !window.__gx) return
    var m = marks.get(el) || { n: 0, done: window.__gx.busy(el) }
    m.n++
    marks.set(el, m)
  })
  document.addEventListener('htmx:afterRequest', function (e) {
    var el = e.detail.elt
    var m = marks.get(el)
    if (m && !--m.n) {
      marks.delete(el)
      m.done()
    }
  })

  // An element with data-gx-close="success", or inside a form with it,
  // closes its overlay when the answer of its request has no error status
  // and no Gx-Error header (REQ-REG-07). The element is still in the page
  // before the swap. The behaviour runtime closes the overlay on gx:close.
  document.addEventListener('htmx:beforeOnLoad', function (e) {
    var el = e.detail.elt
    var at = el && el.closest && el.closest('[data-gx-close="success"]')
    var overlay = at && (at.closest('[data-gx-dismiss]') || at.closest('dialog[open],[popover]:popover-open'))
    var xhr = e.detail.xhr
    if (!overlay || xhr.status < 200 || xhr.status >= 300 || xhr.getResponseHeader('Gx-Error') !== null) return
    overlay.dispatchEvent(new CustomEvent('gx:close', { bubbles: true }))
  })

  // A swap that renders a modal dialog closed closes it first. A morph
  // removes the open attribute, and the browser runs no close steps for
  // that: the dialog stays modal, and the rest of the page stays inert. The
  // counterpart of a dialog is the element with its id in the fragment. A
  // dialog with no id has its counterpart at the same position below its
  // nearest parent with an id, or below the target of an inner swap: the
  // fragment holds its new children. It is the rule of close.ts.
  function shut(fragment, at) {
    var open = document.querySelectorAll('dialog:modal')
    for (var i = 0; i < open.length; i++) {
      var d = open[i]
      var path = []
      var a = d
      while (a && a !== at && !a.id) {
        path.unshift(Array.prototype.indexOf.call(a.parentElement ? a.parentElement.children : [], a))
        a = a.parentElement
      }
      var n = !a ? null : a === at ? fragment : fragment.querySelector('#' + CSS.escape(a.id))
      for (var j = 0; n && j < path.length; j++) n = n.children[path[j]]
      if (n && n.localName === 'dialog' && !n.hasAttribute('open')) d.close()
    }
  }

  // A morph keeps the content that an island wrote (REQ-ISL-04).
  var callbacks = {
    beforeNodeMorphed: function (from) {
      return !(from.hasAttribute && from.hasAttribute('data-ignore-morph'))
    },
  }

  // The swap styles of the Gx patch modes (REQ-ACT-04). The content is the
  // children of the element that carries hx-swap-oob.
  htmx.defineExtension('gx', {
    handleSwap: function (style, target, fragment) {
      if (style.indexOf('gx-') === 0) shut(fragment, style === 'gx-inner' ? target : null)
      if (style === 'gx-morph') {
        return Idiomorph.morph(target, fragment.childNodes, { morphStyle: 'outerHTML', callbacks: callbacks })
      }
      if (style === 'gx-inner') {
        return Idiomorph.morph(target, fragment.childNodes, { morphStyle: 'innerHTML', callbacks: callbacks })
      }
      if (style === 'gx-replace') {
        var nodes = Array.prototype.slice.call(fragment.childNodes)
        target.replaceWith.apply(target, nodes)
        return nodes
      }
      return false
    },
  })
  var root = document.documentElement
  var ext = root.getAttribute('hx-ext')
  root.setAttribute('hx-ext', ext ? ext + ',gx' : 'gx')

  // A write of htmx carries the CSRF token, as a write of the Gx runtime
  // does (SI-03).
  document.addEventListener('htmx:configRequest', function (e) {
    var m = document.cookie.match(/(?:^|; )gx_csrf=([^;]*)/)
    if (m && e.detail.verb !== 'get') e.detail.headers['Gx-CSRF'] = decodeURIComponent(m[1])
  })

  // A request of htmx carries the hash of each fragment of the page, so the
  // server sends only the fragments that differ (REQ-ACT-15, REQ-ACT-16). A
  // GET carries them too, for a poll that calls c.Update. A page with too
  // many fragments for one header sends none.
  document.addEventListener('htmx:configRequest', function (e) {
    var parts = []
    var size = 0
    var els = document.querySelectorAll('[data-gx-h][id]')
    for (var i = 0; i < els.length; i++) {
      var part = els[i].id + '=' + (els[i].getAttribute('data-gx-h') || '')
      size += part.length + 1
      if (size > 4096) return
      parts.push(part)
    }
    if (parts.length > 0) e.detail.headers['Gx-Fragments'] = parts.join(',')
  })

  // The Gx runtime calls apply with the answer of a request that it made.
  window.__gxAdapter = {
    apply: function (res) {
      var to = res.headers.get('HX-Redirect')
      if (to) {
        location.href = to
        return Promise.resolve()
      }
      var transition = (res.headers.get('HX-Reswap') || '').indexOf('transition:true') >= 0
      return res.text().then(function (html) {
        var parsed = document.createElement('template')
        parsed.innerHTML = html
        var head = parsed.content.querySelector('meta[data-gx-head]')
        if (head && window.__gx && window.__gx.mergeHead) window.__gx.mergeHead(head.getAttribute('content') || '')
        return new Promise(function (resolve) {
          htmx.swap(
            document.body,
            html,
            { swapStyle: 'none', swapDelay: 0, settleDelay: 0, transition: transition },
            { afterSettleCallback: resolve },
          )
        })
      })
    },
  }
})()
