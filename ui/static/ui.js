// homelab's only script. The hub program renders every page; this refreshes #app
// (12 s, 2 s while an action settles, paused while hidden, and on a pull down
// from the top), moves between pages without reloading the document, and sends
// Wake, Suspend, the switches and the agent's Stop and Start, then refreshes.
const app = document.getElementById('app')
const errorBox = document.getElementById('action-error')
const pull = document.getElementById('pull')
const partial = { headers: { 'X-Partial': '1' } }
let fastUntil = 0
let timer = 0
let touching = false // never swap the page under a finger
let shown = app.innerHTML // the markup last swapped in, before any panel was opened

// Swap in a page's markup, keeping open whichever <details id> were open.
const swap = (html) => {
  const open = [...app.querySelectorAll('details[id][open]')].map((d) => d.id)
  app.innerHTML = shown = html
  for (const id of open) document.getElementById(id)?.setAttribute('open', '')
}

const schedule = () => {
  clearTimeout(timer)
  timer = setTimeout(refresh, Date.now() < fastUntil ? 2000 : 12000)
}

async function refresh() {
  if (!document.hidden && !touching) {
    try {
      const response = await fetch(location.href, partial)
      const html = await response.text()
      // Same markup: leave the DOM (and focus) alone.
      if (response.ok && html !== shown) swap(html)
    } catch {}
  }
  schedule()
}

const showError = (message) => {
  errorBox.textContent = message
  errorBox.hidden = !message
}

const post = async (url, body) => {
  showError('')
  try {
    const response = await fetch(url, { method: 'POST', body })
    if (!response.ok) showError(`That didn’t work (HTTP ${response.status}).`)
  } catch {
    showError('Couldn’t reach hub.')
  }
  fastUntil = Date.now() + 90_000
  refresh()
}

app.addEventListener('click', (event) => {
  const button = event.target.closest('button[data-post]')
  if (!button || button.disabled) return
  if (button.dataset.confirm && !confirm(button.dataset.confirm)) return
  button.disabled = true
  button.lastChild.textContent = button.dataset.busy
  post(button.dataset.post)
})

// Form-encoded, like a plain form would send.
app.addEventListener('change', (event) => {
  const input = event.target.closest('input[data-setting]')
  if (input) post('/settings', new URLSearchParams({ [input.name]: input.checked }))
})

document.addEventListener('visibilitychange', () => {
  app.classList.toggle('paused', document.hidden)
  if (!document.hidden) refresh()
})

// Pages: swap #app instead of loading the document again, like an app's
// screens. Back and forward return to where the page was scrolled.
const page = /^\/(apps(\/[^/]+)?|activity|agent|system|settings)?$/
history.scrollRestoration = 'manual'

async function go(url, push) {
  try {
    const response = await fetch(url, partial)
    if (!response.ok && response.status !== 404) throw new Error()
    const html = await response.text()
    if (push) {
      history.replaceState({ y: scrollY }, '')
      history.pushState({ y: 0 }, '', url)
    }
    swap(html)
    showError('')
    schedule()
  } catch {
    location.href = url // a full load still works
  }
}

document.addEventListener('click', (event) => {
  const a = event.target.closest('a[href]')
  if (!a || a.target || a.origin !== location.origin || !page.test(a.pathname)) return
  if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
  event.preventDefault()
  go(a.href, true).then(() => scrollTo(0, 0))
})

addEventListener('popstate', (event) => go(location.href, false).then(() => scrollTo(0, event.state?.y ?? 0)))

// Pull to refresh, from the top of the page. Installed, the page has no
// browser around it to do this, and html's overscroll-behavior turns the
// browser's own off in a tab too.
const threshold = 72
let startY = -1
let pulled = 0

const showPull = (px) => {
  pull.classList.toggle('ready', px >= threshold)
  pull.style.opacity = Math.min(1, px / threshold)
  pull.style.transform = `translateY(${px - 56}px) rotate(${px * 4}deg)`
}

addEventListener(
  'touchstart',
  (event) => {
    touching = true
    pulled = 0
    startY = scrollY <= 0 && event.touches.length === 1 && !pull.classList.contains('spinning') ? event.touches[0].clientY : -1
  },
  { passive: true },
)

addEventListener(
  'touchmove',
  (event) => {
    if (startY < 0) return
    const dy = event.touches[0].clientY - startY
    const wasReady = pulled >= threshold
    pulled = dy > 0 && scrollY <= 0 ? Math.min(dy * 0.5, threshold * 1.4) : 0
    if (!wasReady && pulled >= threshold) navigator.vibrate?.(8)
    showPull(pulled)
  },
  { passive: true },
)

const release = async () => {
  touching = false
  if (startY < 0) return
  startY = -1
  if (pulled >= threshold) {
    showPull(threshold)
    pull.classList.add('spinning')
    // At least a beat, so the spin reads as "refreshed", not a flicker.
    await Promise.all([refresh(), new Promise((done) => setTimeout(done, 400))])
    pull.classList.remove('spinning')
  }
  pulled = 0
  pull.classList.add('back')
  showPull(0)
  setTimeout(() => pull.classList.remove('back'), 200)
}
addEventListener('touchend', release)
addEventListener('touchcancel', release)

schedule()
