import { arrange, CELLS, CHARS, COLUMN, fileAt, HEAD, pieces, position } from './layout.js'
import { createPainter } from './painter.js'
import { languageColour, rgb, THEMES } from './themes.js'

const DAY = 86400
const REPLAY = 8000 // milliseconds
const READING = 9   // pixels per line from which text can be read
const FLASH = 9000  // milliseconds a changed file glows

const $ = id => document.getElementById(id)
const calm = matchMedia('(prefers-reduced-motion: reduce)')
const narrow = matchMedia('(max-width: 800px)')
const number = new Intl.NumberFormat('en')
const count = (n, noun, plural = noun + 's') => `${number.format(n)} ${n === 1 ? noun : plural}`

// h builds an element. Text always goes in as text, never as HTML: names, paths
// and code come from indexed repositories.
function h(tag, props = {}, ...children) {
  const el = document.createElement(tag)
  for (const [key, value] of Object.entries(props)) {
    if (key.startsWith('on')) el.addEventListener(key.slice(2), value)
    else if (key === 'colour') el.style.background = value
    else el.setAttribute(key, value)
  }
  el.append(...children.flat())
  return el
}

async function get(path, options) {
  const res = await fetch(path, options)
  if (res.ok) return res
  const body = await res.json().catch(() => ({}))
  throw new Error(body.error || res.statusText)
}
const getJSON = async (path, options) => (await get(path, options)).json()

function ago(seconds) {
  const age = Math.max(0, Date.now() / 1000 - seconds)
  const relative = new Intl.RelativeTimeFormat('en', { numeric: 'auto' })
  if (age < 60) return 'just now'
  for (const [unit, length, until] of [['minute', 60, 3600], ['hour', 3600, DAY], ['day', DAY, 45 * DAY], ['month', 30.4 * DAY, 700 * DAY]]) {
    if (age < until) return relative.format(-Math.round(age / length), unit)
  }
  return relative.format(-Math.round(age / 365 / DAY), 'year')
}

/* Data */

let repos = []
let files = []            // in the order of the wall; file.number is the position
let byID = new Map()
let parts = []            // the pieces of all files
let world = { width: 1, height: 1, columns: 1, band: 1 }
let connections = new Map() // file id to line to [{ to, line, name, uses }]
let changedAt = ''        // time of the last answer about changes

async function fetchWall(ids) {
  const res = await get('/v1/wall' + (ids ? '?files=' + ids.join() : ''))
  const buffer = await res.arrayBuffer()
  const size = new DataView(buffer).getUint32(0, true)
  const header = JSON.parse(new TextDecoder().decode(new Uint8Array(buffer, 4, size)))
  let at = 4 + size
  const list = header.files.map(([id, repo, path, language, lines, times, hash]) => {
    const length = Math.ceil(lines / 2) * CELLS
    const file = { id, repo, path, language, lines, times, hash, ink: new Uint8Array(buffer, at, length), flash: 0 }
    at += length
    return file
  })
  return { repos: header.repos, files: list }
}

async function loadWall() {
  const known = byID
  const first = !known.size
  const fresh = await fetchWall()
  remember()
  repos = fresh.repos.map(repo => ({ ...repo, files: [] }))
  files = fresh.files
  files.forEach((file, i) => {
    file.number = i
    file.repo = repos[file.repo]
    file.repo.files.push(file)
    const old = known.get(file.id)
    if (!first && (old?.hash !== file.hash || old.path !== file.path)) file.flash = performance.now()
    else if (old) file.flash = old.flash
  })
  byID = new Map(files.map(file => [file.id, file]))
  texts.clear()
  const kept = item => ({ ...item, file: byID.get(item.file.id) })
  hits = hits.map(kept).filter(hit => hit.file)
  found = new Set(hits.map(hit => hit.file))
  if (marked) marked = byID.has(marked.file.id) ? kept(marked) : null
  build(first || isHome())
  countWeeks()
  connections = new Map()
  for (const [from, fromLine, to, toLine, name] of await getJSON('/v1/connections')) {
    connect(from, fromLine, { to, line: toLine, name, uses: true })
    connect(to, toLine, { to: from, line: fromLine, name, uses: false })
  }
}

let shape = 1 // width by height that the wall is arranged for

// build arranges the wall. What was in the middle of the picture stays there.
function build(home) {
  const { file, line } = home ? {} : middle
  shape = Math.max(.4, width / Math.max(1, height))
  world = arrange(repos, shape)
  parts = files.flatMap(pieces)
  painter.build(files, parts, world)
  drawNames()
  statesOld = true
  if (home) camera = everything()
  const same = file && byID.get(file.id)
  if (same) {
    const [x, y] = position(same, line)
    camera = { ...camera, x: x + middle.dx, y: y + middle.dy }
    flight = null
  }
}

// remember notes which line is in the middle, before files get new places.
let middle = {}
function remember() {
  const { file, line = 0 } = fileAt(repos, camera.x, camera.y, world.band)
  middle = {}
  if (!file) return
  const [x, y] = position(file, line)
  middle = { file, line, dx: camera.x - x, dy: camera.y - y }
}

function connect(id, line, link) {
  if (!connections.has(id)) connections.set(id, new Map())
  const lines = connections.get(id)
  if (!lines.has(line)) lines.set(line, [])
  lines.get(line).push(link)
}

// refresh replaces files that changed. It says whether they fit their places.
async function refresh(ids) {
  const fresh = (await fetchWall(ids)).files
  const changed = []
  for (const { id, lines, times, hash, ink } of fresh) {
    const file = byID.get(id)
    if (lines + HEAD > file.room) return false
    Object.assign(file, { lines, times, hash, ink: ink.slice(), flash: performance.now() })
    texts.delete(file)
    changed.push(file)
  }
  parts = files.flatMap(pieces)
  painter.redraw(changed, parts)
  countWeeks()
  return true
}

// watch asks what the index has learned since the last time.
async function watch() {
  const begun = performance.now()
  try {
    const news = await getJSON('/v1/changes?since=' + encodeURIComponent(changedAt))
    // The id of a deleted file may belong to another one now.
    const moved = news.new.some(([id, , path]) => byID.get(id)?.path !== path)
    const changed = news.new.filter(([id, hash]) => byID.get(id)?.hash !== hash).map(([id]) => id)
    const same = news.files === files.length && news.repos === repos.length && !moved
    if (!same || changed.length > 200 || (changed.length && !await refresh(changed))) {
      await loadWall()
      render(false)
    }
    changedAt = news.time
    if (changed.length || !same) {
      announce(files.filter(file => file.flash >= begun))
      if (query.length > 1) search(query, true)
    }
    say(files.length ? '' : empty())
  } catch {
    say('Relith does not answer. This page goes on when it runs again.')
  }
  setTimeout(watch, document.hidden ? 15000 : 1500)
}

const say = (...content) => $('message').replaceChildren(...content.flat())
const empty = () => ['Nothing is indexed yet. Add a repository in a terminal, and it appears here.', h('code', {}, 'relith repo add ~/path/to/repository')]

// announce shows a file that has just changed, and goes there when following.
function announce(changed) {
  const file = changed[0]
  wake()
  if (!file) return
  $('latest').hidden = false
  // The text runs from right to left so that the start of a long path is cut.
  $('latest').replaceChildren(h('bdi', {}, `${file.repo.name}/${file.path} changed`))
  $('latest').onclick = () => go({ repo: file.repo.id, file: file.path })
  if (following) go({ repo: file.repo.id, file: file.path })
}

/* Colours */

let theme
const mix = (a, b, t) => `rgb(${rgb(a).map((v, i) => Math.round((v + (rgb(b)[i] - v) * t) * 255)).join()})`
function ageColour(newness) {
  const t = Math.min(.9999, Math.max(0, newness)) * 4
  return mix(theme.age[Math.floor(t)], theme.age[Math.floor(t) + 1], t % 1)
}

function setTheme(name) {
  theme = THEMES[name]
  for (const key of ['paper', 'raised', 'line', 'ink', 'dim', 'accent']) document.documentElement.style.setProperty('--' + key, theme[key])
  for (const button of $('themes').children) button.setAttribute('aria-pressed', button.title === name)
  painter.setTheme(theme)
  try { localStorage.setItem('theme', name) } catch { /* storage may be off */ }
  drawWeeks()
  wake()
}

/* Time */

let now = null    // the time shown, null for the present
let replaying = 0 // when it began
let oldest = 0
let weeks = []
const present = () => Date.now() / 1000

function lastChange(file) {
  if (now === null) return file.times[0]
  let low = 0
  let high = file.times.length
  while (low < high) {
    const middle = (low + high) >> 1
    if (file.times[middle] <= now) high = middle
    else low = middle + 1
  }
  return file.times[low]
}

const newness = (age, span) => (1 + Math.max(0, age) / span) ** -.62

function stateOf(file) {
  const changed = lastChange(file)
  if (changed === undefined) return [0, 0, 0, 0]
  const age = (now ?? present()) - changed
  const flash = replaying ? Math.max(0, 1 - age / (9 * DAY)) * .7 : file.flash ? Math.max(0, 1 - (performance.now() - file.flash) / FLASH) : 0
  return [newness(age, (replaying ? 26 : 16) * DAY), 1, flash, found.has(file) ? 1 : 0]
}

function countWeeks() {
  const all = files.flatMap(file => file.times).sort((a, b) => a - b)
  // A few strange dates must not stretch the whole axis.
  oldest = Math.max((all[Math.floor(all.length * .004)] ?? present()) - 10 * DAY, present() - 6 * 365 * DAY)
  weeks = new Array(Math.max(40, Math.floor((innerWidth - 48) / 5))).fill(0)
  for (const time of all) {
    const at = Math.min(weeks.length - 1, Math.floor((time - oldest) / (present() - oldest) * weeks.length))
    if (at >= 0) weeks[at]++
  }
  drawWeeks()
}

function drawWeeks() {
  const canvas = $('weeks')
  const [w, tall] = [canvas.clientWidth, canvas.clientHeight]
  canvas.width = w * density
  canvas.height = tall * density
  const c = canvas.getContext('2d')
  c.scale(density, density)
  const span = present() - oldest
  const shown = now === null ? 1 : (now - oldest) / span
  const most = Math.max(1, ...weeks)
  const step = (w - 48) / Math.max(1, weeks.length)
  weeks.forEach((n, i) => {
    const at = (i + .5) / weeks.length
    const tallness = 1 + Math.sqrt(n / most) * 36
    c.fillStyle = at <= shown ? ageColour(.12 + newness((shown - at) * span, 60 * DAY)) : theme.raised
    c.fillRect(24 + i * step, 44 - tallness, Math.max(1, step - 1.2), tallness)
  })
  const x = 24 + shown * (w - 48)
  c.fillStyle = theme.ink
  c.fillRect(x - 1, 2, 2, 44)
  $('time').value = shown * 1000
  $('date').textContent = now === null ? 'Now' : new Date(now * 1000).toLocaleDateString('en', { day: 'numeric', month: 'long', year: 'numeric' })
  $('date').style.transform = `translateX(${Math.min(w - 24 - $('date').offsetWidth, Math.max(90, x - $('date').offsetWidth / 2))}px)`
}

function setTime(share) {
  now = share >= 1 ? null : oldest + share * (present() - oldest)
  drawWeeks()
  statesOld = true
  wake()
}

function replay() {
  replaying = performance.now()
  wake()
}
function endReplay() {
  if (!replaying) return
  replaying = 0
  setTime(1)
}

/* Camera */

let width = 1
let height = 1
let density = 1
let camera = { x: 0, y: 0, zoom: 1 } // the middle of the picture and pixels per line
let flight = null
const covered = () => ($('panel').hidden || narrow.matches ? 0 : $('panel').offsetWidth)

// showing returns the camera that shows a rectangle of the wall beside the panel.
function showing(x, y, w, h, most = 40) {
  const zoom = Math.min(most, Math.max(.0001, (width - covered() - 48) / w), (height - 24) / h)
  return { x: x + w / 2 + covered() / 2 / zoom, y: y + h / 2, zoom }
}
const everything = () => showing(0, 0, world.width, world.height)
const isHome = () => Math.abs(camera.zoom / everything().zoom - 1) < .03
const screen = (x, y) => [(x - camera.x) * camera.zoom + width / 2, (y - camera.y) * camera.zoom + height / 2]
const point = (x, y) => [camera.x + (x - width / 2) / camera.zoom, camera.y + (y - height / 2) / camera.zoom]

// flyTo moves out, across and in again on the path that feels shortest
// (van Wijk and Nuij, "Smooth and efficient zooming and panning").
function flyTo(goal) {
  if (calm.matches) {
    camera = goal
    wake()
    return
  }
  const from = { ...camera }
  const [w0, w1] = [width / from.zoom, width / goal.zoom]
  const [dx, dy] = [goal.x - from.x, goal.y - from.y]
  const away = Math.hypot(dx, dy)
  const bend = 1.35
  let length, at // at gives the share of the way and the width of the view
  if (away < w0 * 1e-4) {
    length = Math.abs(Math.log(w1 / w0)) / bend
    at = s => [s / (length || 1), w0 * Math.exp((w1 < w0 ? -1 : 1) * bend * s)]
  } else {
    const b0 = (w1 ** 2 - w0 ** 2 + bend ** 4 * away ** 2) / (2 * w0 * bend ** 2 * away)
    const b1 = (w1 ** 2 - w0 ** 2 - bend ** 4 * away ** 2) / (2 * w1 * bend ** 2 * away)
    const [r0, r1] = [Math.asinh(-b0), Math.asinh(-b1)]
    length = (r1 - r0) / bend
    at = s => [
      w0 / bend ** 2 * (Math.cosh(r0) * Math.tanh(bend * s + r0) - Math.sinh(r0)) / away,
      w0 * Math.cosh(r0) / Math.cosh(bend * s + r0),
    ]
  }
  flight = {
    start: performance.now(),
    time: Math.min(2400, Math.max(400, length * 420)),
    step(t) {
      const eased = t < .5 ? 4 * t ** 3 : 1 - (2 - 2 * t) ** 3 / 2
      const [share, view] = at(eased * length)
      camera = t === 1 ? goal : { x: from.x + dx * share, y: from.y + dy * share, zoom: width / view }
    },
  }
  wake()
}

function zoomBy(factor, x = width / 2, y = height / 2) {
  const [wx, wy] = point(x, y)
  const zoom = Math.max(everything().zoom * .8, Math.min(34, camera.zoom * factor))
  camera = { x: wx - (x - width / 2) / zoom, y: wy - (y - height / 2) / zoom, zoom }
  flight = null
  wake()
}

let marked = null // { file, line }, the line someone went to, counted from 1

function showLine(file, line) {
  line = Math.min(line, file.lines) // only the beginning of a very long file is on the wall
  marked = { file, line }
  const [x, y] = position(file, line ? HEAD + line - 1 : HEAD + Math.min(file.lines, 18))
  const zoom = Math.min(21, (width - covered()) / COLUMN * (narrow.matches ? .97 : .7))
  flyTo({ x: x + COLUMN / 2 + covered() / 2 / zoom, y, zoom })
}
function showRepo(repo) {
  const goal = showing(repo.column * COLUMN, repo.y - world.band, repo.columns * COLUMN, repo.height + world.band, 14)
  const half = (height / 2 - 12) / goal.zoom
  if (world.height > 2 * half) goal.y = Math.max(half, Math.min(world.height - half, goal.y)) // no empty space around the wall
  flyTo(goal)
}

/* Drawing */

let painter
let frame = 0
let statesOld = true
let statesAt = 0
let searching = 0
const ink = $('text').getContext('2d')
const setFont = (weight, px) => { ink.font = `${weight} ${px}px "Martian Mono"`; ink.fontStretch = 'condensed' }

function wake() {
  if (!frame) frame = requestAnimationFrame(draw)
}

function draw(time) {
  frame = 0
  if (replaying) {
    const t = Math.min(1, Math.max(0, (time - replaying) / REPLAY))
    if (t === 1) endReplay()
    else setTime(Math.min(.9999, 1 - (1 - t) ** 1.5))
  }
  if (flight) {
    const t = Math.min(1, Math.max(0, (time - flight.start) / flight.time))
    flight.step(t)
    if (t === 1) flight = null
  }
  const goal = query.length > 1 ? 1 : 0
  searching = Math.abs(goal - searching) < .01 || calm.matches ? goal : searching + (goal - searching) * .15
  const flashing = files.some(file => file.flash && time - file.flash < FLASH + 200)
  if (statesOld || (flashing && time - statesAt > 60)) {
    painter.setStates(files, stateOf)
    statesOld = false
    statesAt = time
  }
  const reading = Math.max(0, Math.min(1, (camera.zoom - 5) / (READING - 5)))
  painter.draw(camera, width, height, searching, reading)
  ink.setTransform(density, 0, 0, density, 0, 0)
  ink.clearRect(0, 0, width, height)
  tags = []
  if (reading) drawText(reading)
  if (hits.length && reading < 1) drawHits(1 - reading)
  placeNames()
  if (replaying || flight || flashing || searching !== goal) wake()
}

// placeNames writes the names of repositories above them, cut at the next one.
function placeNames() {
  for (const repo of repos) {
    const [x, y] = screen(repo.column * COLUMN, repo.y)
    const room = (repo.columns + 2.5) * COLUMN * camera.zoom
    const most = Math.min(world.band * camera.zoom * .72, 72)
    const size = Math.max(Math.min(11, most), Math.min(most, room / (repo.name.length * .62)))
    repo.label.hidden = size < 7 || room < 24 || x + room < 0 || x > width || y < 0 || y - size > height
    if (repo.label.hidden) continue
    repo.label.style.maxWidth = `${room / size * 20}px`
    repo.label.style.transform = `translate(${x}px, ${y - size * .25 - 20}px) scale(${size / 20})`
  }
}

function drawNames() {
  for (const repo of repos) {
    repo.label = h('button', { type: 'button', onclick: () => go({ repo: repo.id }) }, repo.name)
    if (repo.status === 'failed') repo.label.classList.add('failed')
  }
  repos.sort((a, b) => b.length - a.length)
  $('names').replaceChildren(...repos.map(repo => repo.label))
}

function drawHits(strength) {
  const w = Math.max(3, (COLUMN - 2.4) * camera.zoom)
  const tall = Math.max(1.6, camera.zoom)
  for (const halo of hits.length > 3000 ? [0] : [3, 0]) {
    ink.globalAlpha = strength * searching * (halo ? .22 : 1)
    ink.fillStyle = theme.accent
    for (const { file, line } of hits) {
      if (line >= file.lines) continue
      const [x, y] = screen(...position(file, HEAD + line))
      if (x > -w && x < width && y > 0 && y < height) ink.fillRect(x - halo, y - halo, w + 2 * halo, tall + 2 * halo)
    }
  }
  ink.globalAlpha = 1
}

/* Text, once it is large enough to read */

const texts = new Map() // file to lines, or null while they load
let loading = 0
let tags = []           // links to other repositories, as drawn

function textOf(file) {
  if (texts.has(file)) return texts.get(file)
  if (loading >= 8) return null
  if (texts.size > 400) texts.clear()
  loading++
  texts.set(file, null)
  get(`/v1/repos/${file.repo.id}/content?path=${encodeURIComponent(file.path)}`)
    .then(res => res.text(), () => 'This file cannot be read.')
    .then(text => { if (texts.has(file)) texts.set(file, text.split('\n').map(line => line.replaceAll('\t', '    ').replace('\r', ''))) })
    .finally(() => { loading--; wake() })
  return null
}

const KEYWORD = /^(?:func|function|def|fn|class|interface|struct|type|enum|trait|impl|return|if|else|elif|for|while|switch|match|case|import|package|from|use|const|let|var|val|mut|public|private|protected|static|final|void|new|async|await|export|default|try|catch|except|finally|throw|throws|raise|nil|null|None|true|false|True|False|self|this|extends|implements|defer|go|range|chan|in|of|with|as|lambda|yield|SELECT|FROM|WHERE|INSERT|UPDATE|DELETE|CREATE|TABLE|JOIN)$/
const TOKEN = /(\/\/.*|#(?![0-9a-fA-F]{3,8}\b).*|\/\*.*|^\s*\*.*)|("(?:[^"\\]|\\.)*"?|'(?:[^'\\]|\\.)*'?|`[^`]*`?)|([A-Za-z_]\w*)|(\d[\w.]*)/g

function drawText(strength) {
  const line = camera.zoom
  const size = line / 1.5
  const across = (COLUMN - 2.4) * line
  const step = across / CHARS
  const [left, top] = point(0, 0)
  const [right, bottom] = point(width, height)
  const wanted = query.toLowerCase()
  setFont(400, size)
  const squeeze = step / (ink.measureText('0').width || 1)
  ink.globalAlpha = strength
  // write puts text on the grid of characters, whatever the width of the font.
  const write = (text, x, y, colour) => {
    ink.fillStyle = colour
    ink.setTransform(density * squeeze, 0, 0, density, x * density, y * density)
    ink.fillText(text, 0, 0)
    ink.setTransform(density, 0, 0, density, 0, 0)
  }
  for (const { file, line: first, n, at: [px, py] } of parts) {
    if (px > right || px + COLUMN < left || py > bottom || py + n < top || lastChange(file) === undefined) continue
    const text = textOf(file)
    const links = connections.get(file.id)
    for (let k = Math.max(0, Math.floor(top - py)); k < Math.min(n, Math.ceil(bottom - py)); k++) {
      const at = first + k - HEAD
      const [x, y] = screen(px, py + k)
      const base = y + size * 1.08
      if (at === -2) {
        ink.fillStyle = theme.ink
        ink.fillRect(x, y, across, line * 1.1)
        setFont(700, size)
        write(file.path.length > CHARS - 2 ? '…' + file.path.slice(3 - CHARS) : file.path, x + step, base, theme.paper)
        setFont(400, size)
      }
      if (at < 0 || !text || at >= text.length) continue
      const full = text[at]
      const shown = full.length > CHARS ? full.slice(0, CHARS - 1) + '…' : full
      if (marked?.file === file && marked.line === at + 1) {
        ink.fillStyle = theme.raised
        ink.fillRect(x - step, y, across + 2 * step, line)
      }
      if (wanted.length > 1) {
        const lower = shown.toLowerCase()
        ink.fillStyle = theme.accent
        for (let q = lower.indexOf(wanted); q >= 0; q = lower.indexOf(wanted, q + wanted.length)) {
          ink.globalAlpha = strength * .4
          ink.fillRect(x + q * step, y, wanted.length * step, line)
          ink.globalAlpha = strength
        }
      }
      let end = 0
      for (const match of shown.matchAll(TOKEN)) {
        const [token, comment, string, word, digits] = match
        if (match.index > end) write(shown.slice(end, match.index), x + end * step, base, theme.dim)
        write(token, x + match.index * step, base, comment ? theme.dim : string ? theme.string : digits ? theme.number : KEYWORD.test(word) ? theme.keyword : theme.ink)
        end = match.index + token.length
      }
      if (end < shown.length) write(shown.slice(end), x + end * step, base, theme.dim)
      if (links?.has(at + 1)) drawTags(links.get(at + 1), x + across, y, base, line, step, write)
    }
  }
  ink.globalAlpha = 1
}

// drawTags shows at the end of a line which repositories it is linked to. They
// stay inside the column.
function drawTags(links, right, y, base, line, step, write) {
  const seen = new Set()
  for (const link of links) {
    const target = byID.get(link.to)
    const text = target && `${link.uses ? 'calls' : 'called by'} ${target.repo.name}`
    if (!text || seen.has(text) || seen.size === 3) continue
    seen.add(text)
    const w = (text.length + 2) * step
    right -= w + step
    const over = pointer && pointer.x > right && pointer.x < right + w && pointer.y > y && pointer.y < y + line
    ink.fillStyle = over ? theme.ink : theme.accent
    ink.fillRect(right, y, w, line)
    write(text, right + step, base, theme.paper)
    tags.push({ x: right, y, w, h: line, target, line: link.line })
  }
}

/* Search */

let query = ''
let hits = []         // { file, line }, lines counted from 0
let found = new Set() // files with hits
let visited = -1
let typing = 0
let asking = null

// search lights up lines, or finds them again after files have changed.
async function search(text, again = false) {
  asking?.abort()
  query = text.trim()
  if (!again) visited = -1
  let total = 0
  if (query.length > 1) {
    asking = new AbortController()
    try {
      const answer = await getJSON('/v1/lines?q=' + encodeURIComponent(query), { signal: asking.signal })
      total = answer.total
      hits = answer.hits.map(([id, line]) => ({ file: byID.get(id), line })).filter(hit => hit.file)
    } catch (err) {
      if (err.name === 'AbortError') return
      hits = []
      $('found').textContent = err.message
      return
    }
  } else {
    hits = []
  }
  found = new Set(hits.map(hit => hit.file))
  const where = new Set(hits.map(hit => hit.file.repo)).size
  if (!again || visited < 0) $('found').textContent = query.length < 2 ? '' : total ? `${count(total, 'line')} in ${count(where, 'repository', 'repositories')}` : 'No line says that'
  statesOld = true
  wake()
}

function visit(step) {
  if (!hits.length) return
  visited = visited < 0 && step < 0 ? hits.length - 1 : (visited + step + hits.length) % hits.length
  $('found').textContent = `${number.format(visited + 1)} of ${number.format(hits.length)}`
  showLine(hits[visited].file, hits[visited].line + 1)
}

/* What the address asks for. Back, reload and bookmarks work. */

let staying = false // the next change of the address moves nothing
let shown = ''
const go = (params, stay = false) => {
  const next = new URLSearchParams(Object.entries(params).filter(([, v]) => v)).toString()
  staying = stay
  if (next === location.hash.slice(1)) render(!stay)
  else location.hash = next
}

function render(move = true) {
  const wanted = new URLSearchParams(location.hash.slice(1))
  const repo = repos.find(r => String(r.id) === wanted.get('repo'))
  const file = repo?.files.find(f => f.path === wanted.get('file'))
  const line = Number(wanted.get('line')) || 0
  if (move) shown = ''
  $('panel').hidden = !repo
  if (!repo) marked = null
  if (file) filePanel(file)
  else if (repo) repoPanel(repo)
  if (!move) return wake()
  if (file) showLine(file, line)
  else if (repo) showRepo(repo)
  else flyTo(everything())
}
window.addEventListener('hashchange', () => {
  render(!staying)
  staying = false
})

/* Panel */

const row = (label, note, onclick, colour) => h('button', { type: 'button', class: 'row', onclick },
  colour ? h('i', { class: 'swatch', colour }) : [], h('span', {}, label), h('small', {}, note))
const close = () => h('button', { type: 'button', class: 'close', onclick: () => go({}, true) }, 'Close')

// fill shows a panel, and adds to it what has to be asked for.
function fill(key, head, more) {
  if (shown === key) return
  shown = key
  $('panel').replaceChildren(close(), ...head)
  $('panel').scrollTop = 0
  more().then(
    rest => { if (shown === key) $('panel').append(...rest) },
    err => { if (shown === key) $('panel').append(h('p', {}, 'Could not load the rest: ' + err.message)) })
}

function repoPanel(repo) {
  const languages = new Map()
  for (const file of repo.files) languages.set(file.language, (languages.get(file.language) || 0) + file.lines)
  const latest = repo.files.toSorted((a, b) => b.times[0] - a.times[0]).slice(0, 8)
  const lines = repo.files.reduce((sum, file) => sum + file.lines, 0)
  const openFile = path => () => go({ repo: repo.id, file: path })
  fill(`repo ${repo.id} ${lines} ${latest[0]?.times[0]}`, [
    h('h1', {}, repo.name),
    h('p', {}, repo.path),
    h('p', {}, `${count(repo.files.length, 'file')}, ${count(lines, 'line')}`),
    repo.status === 'failed' ? h('p', { role: 'alert' }, 'The last indexing failed. Try again below.') : [],
    h('h2', {}, 'Changed last'),
    latest.map(file => row(file.path, ago(file.times[0]), openFile(file.path))),
    h('h2', {}, 'Languages'),
    [...languages].sort((a, b) => b[1] - a[1]).slice(0, 8).map(([name, n]) =>
      h('div', { class: 'row' }, h('i', { class: 'swatch', colour: languageColour(name) }), h('span', {}, name || 'Other files'), h('small', {}, count(n, 'line')))),
  ].flat(), async () => {
    const hubs = await getJSON(`/v1/repos/${repo.id}/hubs`)
    return [
      ...(hubs.length ? [h('h2', {}, 'Most connected files'), ...hubs.slice(0, 8).map(hub => row(hub.path, count(hub.links, 'link'), openFile(hub.path)))] : []),
      h('div', { class: 'actions' },
        h('button', { type: 'button', onclick: event => reindex(repo, event.currentTarget) }, 'Index again'),
        h('button', { type: 'button', onclick: () => askRemove(repo) }, 'Remove')),
    ]
  })
}

function filePanel(file) {
  const { repo } = file
  const cross = [...(connections.get(file.id)?.values() || [])].flat()
  fill(`file ${file.id} ${file.hash} ${cross.length}`, [
    h('h1', {}, file.path.split('/').at(-1)),
    h('p', {}, file.path),
    h('p', {}, `${count(file.lines, 'line')}, changed ${ago(file.times[0])}, ${count(file.times.length, 'time')} in all`),
    row(repo.name, 'Show repository', () => go({ repo: repo.id })),
  ], async () => {
    const links = await getJSON(`/v1/repos/${repo.id}/links?path=${encodeURIComponent(file.path)}`)
    const list = (title, entries) => (entries.length ? [h('h2', {}, title), ...entries] : [])
    const inside = entries => entries.slice(0, 40).map(link => row(link.path, link.kind, () => go({ repo: repo.id, file: link.path })))
    const outside = cross.filter(link => byID.has(link.to)).slice(0, 40).map(link => {
      const target = byID.get(link.to)
      return row(`${target.repo.name}/${target.path}`, `${link.uses ? 'calls' : 'called by'}: ${link.name}`, () => go({ repo: target.repo.id, file: target.path, line: link.line }))
    })
    const all = [...list('In other repositories', outside), ...list('Uses', inside(links.uses)), ...list('Used by', inside(links.usedBy))]
    return all.length ? all : [h('h2', {}, 'No links'), h('p', {}, 'Relith knows no file that uses this one or is used by it.')]
  })
}

async function reindex(repo, button) {
  button.disabled = true
  button.textContent = 'Indexing'
  try {
    const { files_indexed: n } = await getJSON(`/v1/repos/${repo.id}/index`, { method: 'POST' })
    button.textContent = n ? `${count(n, 'file')} updated` : 'Nothing had changed'
  } catch (err) {
    button.textContent = 'Failed: ' + err.message
  }
  button.disabled = false
}

function askRemove(repo) {
  $('confirm-title').textContent = `Remove ${repo.name}?`
  $('confirm-error').textContent = ''
  $('confirm-remove').onclick = async () => {
    try {
      await get(`/v1/repos/${repo.id}`, { method: 'DELETE' })
      $('confirm').close()
      go({})
    } catch (err) {
      $('confirm-error').textContent = err.message
    }
  }
  $('confirm').showModal()
}
$('confirm-keep').onclick = () => $('confirm').close()

/* Input */

let following = false
let pointer = null
const pointers = new Map()
let travelled = 0

function onTag(x, y) {
  return tags.find(tag => x > tag.x && x < tag.x + tag.w && y > tag.y && y < tag.y + tag.h)
}

const stage = $('text')
const at = event => {
  const box = stage.getBoundingClientRect()
  return { x: event.clientX - box.left, y: event.clientY - box.top }
}

stage.addEventListener('pointerdown', event => {
  if (!pointers.size) travelled = 0
  pointers.set(event.pointerId, at(event))
  stage.setPointerCapture(event.pointerId)
  flight = null
})
stage.addEventListener('pointermove', event => {
  const place = pointer = at(event)
  const before = pointers.get(event.pointerId)
  if (before) {
    const others = [...pointers].filter(([id]) => id !== event.pointerId).map(([, p]) => p)
    pointers.set(event.pointerId, place)
    travelled += Math.hypot(place.x - before.x, place.y - before.y)
    if (others.length) {
      const apart = p => Math.hypot(p.x - others[0].x, p.y - others[0].y)
      zoomBy(apart(place) / Math.max(1, apart(before)), (place.x + others[0].x) / 2, (place.y + others[0].y) / 2)
    }
    const share = pointers.size
    camera = { ...camera, x: camera.x - (place.x - before.x) / camera.zoom / share, y: camera.y - (place.y - before.y) / camera.zoom / share }
    stage.classList.toggle('dragging', travelled > 4)
    $('tip').hidden = true
    return wake()
  }
  const tag = onTag(place.x, place.y)
  const under = camera.zoom < READING && fileAt(repos, ...point(place.x, place.y), world.band)
  stage.classList.toggle('pointing', Boolean(tag || under?.repo))
  if (tags.length) wake()
  tip(under, place)
})
function tip(under, place) {
  $('tip').hidden = !under?.repo
  if (!under?.repo) return
  const { repo, file } = under
  $('tip').textContent = file ? `${repo.name}/${file.path}, changed ${ago(lastChange(file) ?? file.times[0])}` : `${repo.name}, ${count(repo.files.length, 'file')}`
  $('tip').style.transform = `translate(${Math.max(4, Math.min(place.x + 14, width - $('tip').offsetWidth - 8))}px, ${Math.min(place.y + 18, height - 32)}px)`
}
for (const type of ['pointerup', 'pointercancel']) {
  stage.addEventListener(type, event => {
    pointers.delete(event.pointerId)
    stage.classList.remove('dragging')
    if (type === 'pointerup' && !pointers.size && travelled < 5) press(at(event))
  })
}
function press({ x, y }) {
  const tag = onTag(x, y)
  if (tag) return go({ repo: tag.target.repo.id, file: tag.target.path, line: tag.line })
  const { repo, file, line } = fileAt(repos, ...point(x, y), world.band)
  $('tip').hidden = true
  if (file) go({ repo: repo.id, file: file.path, line }, camera.zoom >= READING)
  else if (repo) go({ repo: repo.id })
}
stage.addEventListener('pointerleave', () => { pointer = null; $('tip').hidden = true })
stage.addEventListener('wheel', event => {
  event.preventDefault()
  const { x, y } = at(event)
  $('tip').hidden = true
  zoomBy(Math.exp(-event.deltaY * (event.deltaMode ? 16 : 1) * (event.ctrlKey ? .01 : .0018)), x, y)
}, { passive: false })
stage.addEventListener('keydown', event => {
  const step = 90 / camera.zoom
  const [dx, dy] = { ArrowLeft: [-step, 0], ArrowRight: [step, 0], ArrowUp: [0, -step], ArrowDown: [0, step] }[event.key] || [0, 0]
  if (event.key === '+' || event.key === '=') zoomBy(1.4)
  else if (event.key === '-') zoomBy(1 / 1.4)
  else if (dx || dy) {
    event.preventDefault()
    flight = null
    camera = { ...camera, x: camera.x + dx, y: camera.y + dy }
    wake()
  }
})

$('home').onclick = () => go({})
$('query').addEventListener('input', () => {
  endReplay()
  clearTimeout(typing)
  typing = setTimeout(() => search($('query').value), 150)
})
$('follow').onclick = () => {
  following = !following
  $('follow').setAttribute('aria-pressed', following)
}
$('time').addEventListener('input', () => { replaying = 0; setTime($('time').value / 1000) })
$('replay').onclick = replay
document.addEventListener('keydown', event => {
  if ($('confirm').open) return
  const inQuery = document.activeElement === $('query')
  if (event.key === 'Escape') {
    if (!isHome() || location.hash.length > 1) go({})
    else {
      $('query').value = ''
      search('')
    }
  } else if (event.key === 'Enter' && inQuery) visit(event.shiftKey ? -1 : 1)
  else if (event.key === '/' && !inQuery) {
    event.preventDefault()
    $('query').focus()
  }
})

function resize() {
  const home = isHome()
  density = Math.min(devicePixelRatio || 1, 2)
  width = stage.clientWidth
  height = stage.clientHeight
  for (const canvas of [$('wall'), stage]) {
    canvas.width = width * density
    canvas.height = height * density
  }
  if (Math.abs(Math.log(width / Math.max(1, height) / shape)) > .25 && files.length) {
    remember()
    build(home)
    if (!home) render()
  } else if (home) camera = everything()
  countWeeks()
  wake()
}

async function start() {
  for (const [name, { age, swatch = age }] of Object.entries(THEMES)) {
    $('themes').append(h('button', { type: 'button', title: name, 'aria-label': name, onclick: () => setTheme(name) }, swatch.map(colour => h('i', { colour }))))
  }
  painter = createPainter($('wall'))
  $('wall').addEventListener('webglcontextrestored', () => location.reload())
  $('wall').addEventListener('webglcontextlost', event => event.preventDefault())
  let saved
  try { saved = localStorage.getItem('theme') } catch { /* storage may be off */ }
  setTheme(saved in THEMES ? saved : 'Aurora')
  resize()
  await document.fonts.load('400 12px "Martian Mono"')
  changedAt = (await getJSON('/v1/changes')).time
  await loadWall()
  say(files.length ? '' : empty())
  new ResizeObserver(resize).observe(stage)
  if (location.hash.length > 1) render()
  else if (files.length && !calm.matches) replay()
  setTimeout(watch, 1500)
}
start().catch(err => say('The wall cannot be shown: ' + err.message))
