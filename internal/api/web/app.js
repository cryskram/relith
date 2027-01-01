import { arrange, arrangeLinks, CELLS, CHARS, COLUMN, fileAt, fit, GUTTER, HEAD, position, rowPlace, WIDTH } from './layout.js'
import { createPainter } from './painter.js'
import { languageColour, rgb, THEMES } from './themes.js'

const DAY = 86400
const REPLAY = 8000 // milliseconds
const READING = 9   // pixels per line from which text can be read
const FLASH = 9000  // milliseconds a changed file glows

const $ = id => document.getElementById(id)
const calm = matchMedia('(prefers-reduced-motion: reduce)')
const narrow = matchMedia('(max-width: 1000px)')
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
let connections = new Map() // file id to line to [{ to, line, name, uses }]
let pairs = []            // linked repositories: { from, to, names, count }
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
  const places = new Map(files.map(file => [`${file.repo.id} ${file.path}`, placeNow(file)]))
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
  connections = new Map()
  const linked = new Map()
  for (const [from, fromLine, to, toLine, name] of await getJSON('/v1/connections')) {
    connect(from, fromLine, { to, line: toLine, name, uses: true })
    connect(to, toLine, { to: from, line: fromLine, name, uses: false })
    const [a, b] = [byID.get(from)?.repo, byID.get(to)?.repo]
    if (!a || !b) continue
    const key = `${a.id} ${b.id}`
    if (!linked.has(key)) linked.set(key, { from: a, to: b, names: new Map() })
    const { names } = linked.get(key)
    if (!names.has(name)) names.set(name, { name, from: byID.get(from), fromLine, to: byID.get(to), toLine })
  }
  pairs = [...linked.values()].map(pair => ({ ...pair, count: pair.names.size })).sort((a, b) => b.count - a.count)
  build(first || isHome(), file => places.get(`${file.repo.id} ${file.path}`))
  countWeeks()
}

let rows = {} // where the list of repositories and its arcs are

// build arranges the wall. What was in the middle of the picture stays there.
function build(home, before) {
  arrange(repos, width, height)
  rows = arrangeLinks(repos, pairs, width, height)
  built = [width, height]
  painter.build(files)
  move(before && !calm.matches ? file => before(file) || [file.x + file.w / 2, file.y + file.h / 2, 0, 0] : null)
  drawNames()
  statesOld = true
  if (home) camera = everything()
  const same = middle.file && byID.get(middle.file.id)
  if (!home && same) {
    camera = { ...camera, x: same.x + middle.dx * same.w, y: same.y + middle.dy * same.h }
    flight = null
  }
}

/* Two views of the same files: the wall, and the list of repositories with the
   links between them. Files fly from one to the other. */

let view = 'wall'
let built = [1, 1]
let moving = null  // when files began to fly
let moved = 1      // how far they are, from 0 to 1
let cameFrom = null
const MOVE = 1100  // milliseconds
const placeIn = (name, file) => (name === 'wall' ? [file.x, file.y, file.w, file.h] : rowPlace(file))
const placeNow = file => {
  const goal = placeIn(view, file)
  if (moved === 1 || !cameFrom) return goal
  const start = cameFrom(file)
  return goal.map((v, i) => start[i] + (v - start[i]) * moved)
}

function move(startOf) {
  cameFrom = startOf
  painter.move(files, file => placeIn(view, file), startOf)
  moving = startOf ? performance.now() : null
  moved = startOf ? 0 : 1
}

function setView(name) {
  for (const button of $('views').children) button.setAttribute('aria-pressed', button.dataset.view === name)
  if (name === view) return
  const before = new Map(files.map(file => [file, placeNow(file)]))
  view = name
  focus(null)
  move(calm.matches ? null : file => before.get(file))
  wake()
}

// remember notes which file is in the middle, before files get new places.
let middle = {}
function remember() {
  const { file } = view === 'wall' ? fileAt(repos, camera.x, camera.y) : {}
  middle = file ? { file, dx: (camera.x - file.x) / file.w, dy: (camera.y - file.y) / file.h } : {}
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
    if (lines > file.room) return false
    Object.assign(file, { lines, times, hash, ink: ink.slice(), flash: performance.now() })
    fit(file)
    texts.delete(file)
    changed.push(file)
  }
  painter.redraw(files, changed)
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
    rail() // the times in it go on
    say(files.length ? '' : empty())
  } catch {
    say('Relith does not answer. This page goes on when it runs again.')
  }
  setTimeout(watch, document.hidden ? 15000 : 1500)
}

const say = (...content) => $('message').replaceChildren(...content.flat())
const empty = () => ['Nothing is indexed yet. Add a repository in a terminal, and it appears here.', h('code', {}, 'relith repo add ~/path/to/repository')]

// announce tells of a file that has just changed, and goes there when following.
function announce(changed) {
  const file = changed[0]
  wake()
  if (!file) return
  render(false)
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
  shown = ''
  if (repos.length) render(false)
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

// newness is 1 for what has just changed and 0 for what is a year old. Every step
// of the colours covers about four times as long as the one before.
const newness = (age, span = 1) => Math.max(0, 1 - Math.log1p(Math.max(0, age) / DAY / span) / Math.log1p(365))

function stateOf(file) {
  const changed = lastChange(file)
  if (changed === undefined) return [0, 0, 0, 0]
  const age = (now ?? present()) - changed
  const flash = replaying ? Math.max(0, 1 - age / (9 * DAY)) * .7 : file.flash ? Math.max(0, 1 - (performance.now() - file.flash) / FLASH) : 0
  return [newness(age, replaying ? 4 : 1), 1, flash, (focused ? focused.lit.has(file) : found.has(file)) ? 1 : 0]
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
    c.fillStyle = at <= shown ? ageColour(newness((shown - at) * span)) : theme.raised
    c.fillRect(24 + i * step, 50 - tallness, Math.max(1, step - 1.2), tallness)
  })
  const x = 24 + shown * (w - 48)
  c.fillStyle = theme.ink
  c.fillRect(x - 1, 8, 2, 44)
  c.font = '400 12px "Martian Mono"'
  c.fontStretch = 'condensed'
  c.fillStyle = theme.dim
  const day = new Date(oldest * 1000)
  const months = span / 30.4 / DAY
  const every = [1, 2, 3, 6, 12].find(n => months / n * 76 < w) || 12
  for (let month = new Date(day.getFullYear(), day.getMonth() + 1, 1); month / 1000 < present(); month.setMonth(month.getMonth() + 1)) {
    if (month.getMonth() % every || (present() - month / 1000) / span * (w - 48) < 90 || (month / 1000 - oldest) / span * (w - 48) < 50) continue
    const text = month.toLocaleDateString('en', month.getMonth() ? { month: 'short' } : { year: 'numeric' })
    c.fillText(text, 24 + (month / 1000 - oldest) / span * (w - 48), 68)
  }
  $('time').value = shown * 1000
  $('date').textContent = now === null ? 'Now' : new Date(now * 1000).toLocaleDateString('en', { day: 'numeric', month: 'long', year: 'numeric' })
  $('date').style.transform = `translateX(${Math.min(w - 20 - $('date').offsetWidth, Math.max(90, x - $('date').offsetWidth / 2))}px)`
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

// showing returns the camera that shows a rectangle of the wall.
const showing = (x, y, w, h, most = 40) => ({ x: x + w / 2, y: y + h / 2, zoom: Math.min(most, width / w, height / h) })
const everything = () => showing(0, 0, width, height)
const isHome = () => Math.abs(camera.zoom - 1) < .03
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
  if (view === 'links') return
  const [wx, wy] = point(x, y)
  const { repo, file } = fileAt(repos, wx, wy)
  const most = 34 / (file?.scale ?? repo?.most ?? 1) // pixels per line
  const zoom = Math.max(.8, Math.min(Math.max(most, camera.zoom), camera.zoom * factor))
  camera = { x: wx - (x - width / 2) / zoom, y: wy - (y - height / 2) / zoom, zoom }
  flight = null
  wake()
}

let marked = null // { file, line }, the line someone went to, counted from 1

function showLine(file, line) {
  line = Math.min(line, file.lines) // only the beginning of a very long file is on the wall
  marked = { file, line }
  const size = Math.min(19, width / COLUMN * (narrow.matches ? .97 : .8)) // pixels per line
  const rows = height / size
  const [x, y] = position(file, line ? line - 1 : Math.min(file.lines, Math.floor(rows / 2) - HEAD))
  flyTo({ x: x + COLUMN / 2 * file.scale, y, zoom: size / file.scale })
}
function showRepo(repo) {
  const goal = showing(repo.x, repo.y, repo.w, repo.h)
  goal.zoom *= .96
  flyTo(goal)
}

/* Drawing */

let painter
let frame = 0
let statesOld = true
let statesAt = 0
let dimmed = 0
const ink = $('text').getContext('2d')
const setFont = (weight, px, stretch = 'condensed') => { ink.font = `${weight} ${px}px "Martian Mono"`; ink.fontStretch = stretch }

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
  if (moving) {
    const t = Math.min(1, Math.max(0, (time - moving) / MOVE))
    moved = t < .5 ? 4 * t ** 3 : 1 - (2 - 2 * t) ** 3 / 2
    if (t === 1) moving = null
  }
  const goal = focused?.repos || query.length > 1 ? 1 : focused ? .4 : 0
  dimmed = Math.abs(goal - dimmed) < .01 || calm.matches ? goal : dimmed + (goal - dimmed) * .18
  const flashing = files.some(file => file.flash && time - file.flash < FLASH + 200)
  if (statesOld || (flashing && time - statesAt > 60)) {
    painter.setStates(files, stateOf)
    for (const repo of repos) repo.unborn = now !== null && repo.files.every(file => lastChange(file) === undefined)
    statesOld = false
    statesAt = time
  }
  painter.draw(camera, width, height, moved, dimmed)
  ink.setTransform(density, 0, 0, density, 0, 0)
  ink.clearRect(0, 0, width, height)
  tags = []
  if (view === 'links') drawArcs(moved)
  else if (!moving) drawWall()
  placeNames()
  if (replaying || flight || moving || flashing || dimmed !== goal) wake()
}

function drawWall() {
  const [left, top] = point(0, 0)
  const [right, bottom] = point(width, height)
  for (const file of files) {
    if (file.x > right || file.y > bottom || file.x + file.w < left || file.y + file.h < top || lastChange(file) === undefined) continue
    const line = file.scale * camera.zoom // pixels
    const reading = Math.max(0, Math.min(1, (line - 5) / (READING - 5)))
    if (reading) drawText(file, line, reading)
    else if (file.w * camera.zoom > 120 && file.h * camera.zoom > 50) label(file.path.split('/').at(-1), ...screen(file.x, file.y), file.w * camera.zoom, 600)
  }
  if (hits.length) drawHits()
  drawFolders()
  if (focused) drawCurves()
}

// label writes a name on the wall, on a patch of paper. It returns whether there
// was room.
function label(text, x, y, room, weight = 400) {
  setFont(weight, 11)
  const w = ink.measureText(text).width + 8
  if (w > room - 4) return false
  ink.fillStyle = theme.paper
  ink.globalAlpha = .82
  ink.fillRect(x + 1, y + 1, w, 16)
  ink.globalAlpha = 1
  ink.fillStyle = theme.ink
  ink.fillText(text, x + 5, y + 12.5)
  return true
}

// drawFolders names the folders that are large enough and not yet readable.
function drawFolders() {
  const taken = []
  for (const repo of repos) {
    if (!repo.folders || repo.unborn || (repo.most / 1.5) * camera.zoom > 3) continue
    const wide = repo.folders.filter(folder => folder.w * camera.zoom >= 56 && folder.h * camera.zoom >= 34)
    if (wide.filter(folder => !folder.depth).length < 2 && repo.w * camera.zoom < 300) continue // one name says nothing
    for (const { name, x: fx, y: fy, w, h } of wide) {
      const [room, tall] = [w * camera.zoom, h * camera.zoom]
      const [x, y] = screen(fx, fy)
      if (x > width || y > height || x + room < 0 || y + tall < 0) continue
      if (taken.some(([tx, ty]) => Math.abs(tx - x) < 60 && Math.abs(ty - y) < 17)) continue
      if (label(name, x, y, room)) taken.push([x, y])
    }
  }
}

// placeNames writes the names of repositories above them, or beside their row
// in the list.
function placeNames() {
  const t = moving || view === 'links' ? (view === 'links' ? moved : 1 - moved) : 0
  for (const repo of repos) {
    if (!repo.label || !repo.row) continue
    const [x, y] = screen(repo.x, repo.y)
    const room = repo.w * camera.zoom
    // Close up, a name stays in sight as long as its repository does.
    const size = Math.min(repo.size * camera.zoom, 64)
    const top = camera.zoom > 1.1 ? Math.max(y, Math.min(2, y + (repo.h - repo.size) * camera.zoom)) : y
    const end = [x, top, size, room]
    const rowRoom = rows.start - rows.block - 12
    const rowSize = Math.min(repo.row.size, rowRoom / (repo.name.length * (repo.wide ? .8 : .56)))
    const long = Math.min(rowRoom, repo.label.long * rowSize / 20)
    const row = [rowRoom - long, repo.row.middle - rowSize * .62, rowSize, rowRoom]
    const [lx, ly, s, most] = end.map((v, i) => v + (row[i] - v) * t)
    repo.label.hidden = s < 5 || (!t && (x + room < 0 || x > width || y > height || y + repo.h * camera.zoom < 0))
    if (repo.label.hidden) continue
    repo.label.style.maxWidth = `${most / s * 20}px`
    repo.label.style.transform = `translate(${lx}px, ${ly}px) scale(${s / 20})`
    repo.label.classList.toggle('away', Boolean(repo.unborn || (focused?.repos && !focused.repos.has(repo))))
  }
}

function drawNames() {
  for (const repo of repos) {
    repo.label = h('button', {
      type: 'button',
      onclick: () => go({ repo: repo.id, view: view === 'links' ? view : '' }),
      onpointerenter: () => focus(repo),
      onpointerleave: () => focus(null),
      onfocus: () => focus(repo),
      onblur: () => focus(null),
    }, repo.name)
    repo.label.classList.toggle('wide', Boolean(repo.wide))
    repo.label.classList.toggle('failed', repo.status === 'failed')
  }
  repos.sort((a, b) => b.weight - a.weight)
  $('names').replaceChildren(...repos.filter(repo => repo.files.length).map(repo => repo.label))
  for (const { label } of repos) label.long = label.offsetWidth
}

function drawHits() {
  for (const halo of hits.length > 3000 ? [0] : [2.5, 0]) {
    ink.globalAlpha = dimmed * (halo ? .25 : 1)
    ink.fillStyle = theme.accent
    for (const { file, line } of hits) {
      const size = file.scale * camera.zoom
      if (line >= file.lines || size > READING) continue
      const [x, y] = screen(...position(file, line))
      if (x < -50 || x > width || y < 0 || y > height) continue
      ink.fillRect(x - halo, y - halo, Math.max(3, WIDTH * size) + 2 * halo, Math.max(1.6, size) + 2 * halo)
    }
  }
  ink.globalAlpha = 1
}

/* Links. Pointing at a repository or a file shows what it is connected to. */

let focused = null // { lit: files, repos, curves: [[file or repository, another]], pair }

function focus(target, pair = null) {
  if (!target && !pair && !focused) return
  focused = null
  if (pair) {
    focused = { pair, repos: new Set([pair.from, pair.to]), curves: [] }
  } else if (target?.files) {
    const own = pairs.filter(p => p.from === target || p.to === target)
    focused = { repo: target, repos: new Set([target, ...own.flatMap(p => [p.from, p.to])]), curves: own.slice(0, 40).map(p => [p.from, p.to, p.count]) }
  }
  if (focused) focused.lit = new Set([...focused.repos].flatMap(repo => repo.files))
  statesOld = true
  wake()
}

// focusFile lights up the files linked to one.
async function focusFile(file) {
  const links = await linksOf(file).catch(() => null)
  if (!links || hovered?.file !== file) return
  const byPath = new Map(file.repo.files.map(f => [f.path, f]))
  const curves = [
    ...links.uses.map(link => [file, byPath.get(link.path), 1]),
    ...links.usedBy.map(link => [byPath.get(link.path), file, 1]),
    ...crossLinks(file).map(link => (link.uses ? [file, byID.get(link.to), 3] : [byID.get(link.to), file, 3])),
  ].filter(([from, to]) => from && to).slice(0, 120)
  focused = { file, lit: new Set([file, ...curves.flatMap(([from, to]) => [from, to])]), curves }
  statesOld = true
  wake()
}

const linkCache = new Map()
function linksOf(file) {
  const key = `${file.id} ${file.hash}`
  if (linkCache.size > 500) linkCache.clear()
  if (!linkCache.has(key)) {
    const asked = getJSON(`/v1/repos/${file.repo.id}/links?path=${encodeURIComponent(file.path)}`)
    asked.catch(() => linkCache.delete(key))
    linkCache.set(key, asked)
  }
  return linkCache.get(key)
}
const crossLinks = file => [...(connections.get(file.id)?.values() || [])].flat().filter(link => byID.has(link.to))

// drawCurves connects tiles on the wall. A curve is brightest where it arrives:
// at what is used.
function drawCurves() {
  const middle = item => screen(item.x + item.w / 2, item.y + item.h / 2)
  for (const [from, to, n] of focused.curves) {
    const [[x1, y1], [x2, y2]] = [middle(from), middle(to)]
    const bend = Math.min(160, Math.hypot(x2 - x1, y2 - y1) * .35)
    ink.beginPath()
    ink.moveTo(x1, y1)
    ink.bezierCurveTo(x1, Math.max(Math.min(y1, 4), y1 - bend), x2, Math.max(Math.min(y2, 4), y2 - bend), x2, y2)
    stroke(ink.createLinearGradient(x1, y1, x2, y2), Math.min(7, .9 + Math.sqrt(n) * .35), 1)
    ink.beginPath()
    ink.arc(x2, y2, 3, 0, 7)
    ink.fillStyle = theme.ink
    ink.fill()
  }
}
function stroke(gradient, thick, strength) {
  gradient.addColorStop(0, theme.age[2])
  gradient.addColorStop(.55, theme.age[3])
  gradient.addColorStop(1, theme.ink)
  ink.strokeStyle = gradient
  ink.lineWidth = thick
  ink.globalAlpha = strength
  ink.stroke()
  ink.globalAlpha = 1
}

const arcOf = ({ from, to }) => {
  const [y1, y2] = [from.row.middle, to.row.middle]
  return { x: rows.start + 7, y: (y1 + y2) / 2, rx: (Math.abs(y2 - y1) / rows.longest) ** .72 * (rows.right - rows.start - 14), ry: Math.abs(y2 - y1) / 2, y1, y2 }
}
function drawArcs(strength) {
  const chosen = pair => (focused?.pair ? focused.pair === pair : focused?.repo ? pair.from === focused.repo || pair.to === focused.repo : null)
  for (const front of [false, true]) {
    for (const pair of pairs.toReversed()) {
      const mine = chosen(pair)
      if (Boolean(mine) !== front) continue
      const { x, y, rx, ry, y1, y2 } = arcOf(pair)
      ink.beginPath()
      ink.ellipse(x, y, rx, ry, 0, -Math.PI / 2, Math.PI / 2)
      stroke(ink.createLinearGradient(0, y1, 0, y2), .7 + Math.sqrt(pair.count) * .42, strength ** 3 * (mine === null ? .5 : mine ? 1 : .07))
    }
  }
}

// linkAt returns the row or the arc at a point of the list.
function linkAt(x, y) {
  if (x < rows.start + 4) return { repo: repos.find(({ row }) => row && y >= row.y && y < row.y + row.h) }
  let best = 7
  let pair
  for (const p of pairs) {
    const arc = arcOf(p)
    const away = Math.abs(Math.hypot((x - arc.x) / arc.rx, (y - arc.y) / arc.ry) - 1) * Math.min(arc.rx, arc.ry)
    if (away < best) { best = away; pair = p }
  }
  return { pair }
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
    .finally(() => { loading--; wake(); if (hovered?.file === file) showTip() })
  return null
}

const KEYWORD = /^(?:func|function|def|fn|class|interface|struct|type|enum|trait|impl|return|if|else|elif|for|while|switch|match|case|import|package|from|use|const|let|var|val|mut|public|private|protected|static|final|void|new|async|await|export|default|try|catch|except|finally|throw|throws|raise|nil|null|None|true|false|True|False|self|this|extends|implements|defer|go|range|chan|in|of|with|as|lambda|yield|SELECT|FROM|WHERE|INSERT|UPDATE|DELETE|CREATE|TABLE|JOIN)$/
const TOKEN = /(\/\/.*|#(?![0-9a-fA-F]{3,8}\b).*|\/\*.*|^\s*\*.*)|("(?:[^"\\]|\\.)*"?|'(?:[^'\\]|\\.)*'?|`[^`]*`?)|([A-Za-z_]\w*)|(\d[\w.]*)/g

// drawText writes the lines of a file that can be seen, each so many pixels tall.
function drawText(file, line, strength) {
  const size = line / 1.5
  const across = WIDTH * line
  const step = across / CHARS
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
  const [fx, fy] = screen(file.x, file.y)
  const room = Math.floor(file.w * camera.zoom / step)
  ink.fillStyle = theme.raised
  ink.fillRect(fx, fy, file.w * camera.zoom - 2, line * 2.6)
  setFont(700, size)
  write(file.path.length > room - 4 ? '…' + file.path.slice(5 - room) : file.path, fx + 2 * step, fy + line * 1.7, theme.ink)
  setFont(400, size)

  const text = textOf(file)
  const links = connections.get(file.id)
  for (let first = 0; first < Math.max(1, file.lines); first += file.rows) {
    const [px, py] = screen(...position(file, first))
    if (px > width || px + COLUMN * line < 0) continue
    const x = px + GUTTER * line
    const last = Math.min(file.lines, first + file.rows, first + Math.ceil((height - py) / line))
    for (let at = first + Math.max(0, Math.floor(-py / line)); at < last; at++) {
      const y = py + (at - first) * line
      const base = y + size * 1.08
      if (marked?.file === file && marked.line === at + 1) {
        ink.fillStyle = theme.raised
        ink.fillRect(px, y, across + GUTTER * line, line)
        ink.fillStyle = theme.accent
        ink.fillRect(px, y, Math.max(2, step * .3), line)
      }
      const digits = String(at + 1)
      write(digits, x - (digits.length + 1.6) * step, base, theme.line)
      if (!text || at >= text.length) continue
      const full = text[at]
      const shown = full.length > CHARS ? full.slice(0, CHARS - 1) + '…' : full
      const lower = words.length ? shown.toLowerCase() : ''
      for (const word of words) {
        ink.fillStyle = theme.accent
        for (let q = lower.indexOf(word); q >= 0; q = lower.indexOf(word, q + word.length)) {
          ink.globalAlpha = strength * .4
          ink.fillRect(x + q * step, y, word.length * step, line)
          ink.globalAlpha = strength
        }
      }
      let end = 0
      for (const match of shown.matchAll(TOKEN)) {
        const [token, comment, string, word, digit] = match
        if (match.index > end) write(shown.slice(end, match.index), x + end * step, base, theme.dim)
        write(token, x + match.index * step, base, comment ? theme.dim : string ? theme.string : digit ? theme.number : KEYWORD.test(word) ? theme.keyword : theme.ink)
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
let words = []        // what was looked for, after corrections
let hits = []         // { file, line }, lines counted from 0
let found = new Set() // files with hits
let visited = -1
let typing = 0
let asking = null
let meant = { instead: '', suggestion: '' }
let picked = false    // something was opened since the last search

// search lights up lines and lists the best files, or finds them again after
// files have changed.
async function search(text, again = false) {
  asking?.abort()
  query = text.trim()
  if (!again) { visited = -1; picked = false; hover(null); focus(null) }
  let total = 0
  if (query.length > 1) {
    asking = new AbortController()
    try {
      const answer = await getJSON('/v1/lines?q=' + encodeURIComponent(query), { signal: asking.signal })
      total = answer.total
      words = answer.words
      meant = answer
      hits = answer.hits.map(([id, line]) => ({ file: byID.get(id), line })).filter(hit => hit.file)
    } catch (err) {
      if (err.name === 'AbortError') return
      hits = []
      $('found').textContent = err.message
      return
    }
  } else {
    hits = []
    words = []
  }
  found = new Set(hits.map(hit => hit.file))
  if (!again || visited < 0) $('found').textContent = query.length < 2 ? '' : total ? count(total, 'line') : 'No line says that'
  statesOld = true
  rail()
  wake()
}

function visit(step) {
  if (!hits.length) return
  visited = visited < 0 && step < 0 ? hits.length - 1 : (visited + step + hits.length) % hits.length
  $('found').textContent = `${number.format(visited + 1)} of ${number.format(hits.length)}`
  setView('wall')
  showLine(hits[visited].file, hits[visited].line + 1)
}

/* What the address asks for. Back, reload and bookmarks work. */

let staying = false // the next change of the address moves nothing
const go = (params, stay = false) => {
  const next = new URLSearchParams(Object.entries(params).filter(([, v]) => v)).toString()
  staying = stay
  if (next === location.hash.slice(1)) render(!stay)
  else location.hash = next
}

// address returns what is open.
function address() {
  const wanted = new URLSearchParams(location.hash.slice(1))
  const repo = repos.find(r => String(r.id) === wanted.get('repo'))
  const other = repos.find(r => String(r.id) === wanted.get('to'))
  return {
    repo,
    file: repo?.files.find(f => f.path === wanted.get('file')),
    pair: other && pairs.find(pair => pair.from === repo && pair.to === other),
    line: Number(wanted.get('line')) || 0,
    links: wanted.get('view') === 'links',
  }
}

function render(move = true) {
  const { repo, file, line, links } = address()
  if (move) { shown = ''; picked = Boolean(repo) }
  if (!file) marked = null
  rail()
  if (!move) return wake()
  setView(links ? 'links' : 'wall')
  if (links || !repo) flyTo(everything())
  else if (file) showLine(file, line)
  else showRepo(repo)
}
window.addEventListener('hashchange', () => {
  render(!staying)
  staying = false
})

/* The rail says more about what is shown */

let shown = ''
function rail() {
  const { repo, file, pair, links } = address()
  $('rail').classList.toggle('resting', !repo && query.length < 2)
  if (query.length > 1 && !picked) resultRail()
  else if (file) fileRail(file)
  else if (pair) pairRail(pair)
  else if (repo) repoRail(repo)
  else if (links) linksRail()
  else homeRail()
}

const row = (title, more, note, onclick, before = []) => h('button', { type: 'button', class: 'row', onclick },
  before, h('span', {}, title, more ? h('em', {}, more) : []), h('small', {}, note))

// fill puts something new into the rail, and adds what has to be asked for.
function fill(key, head, more = async () => []) {
  if (shown === key) return
  const same = shown.split(' ', 2).join() === key.split(' ', 2).join() // only newer
  const top = same ? $('rail').scrollTop : 0
  shown = key
  const back = address().repo && query.length > 1 && picked ? [h('button', { type: 'button', class: 'back', onclick: () => { picked = false; rail() } }, `Back to results for ${query}`)] : []
  $('rail').replaceChildren(...[back, ...head].flat(2))
  $('rail').scrollTop = top
  more().then(
    rest => { if (shown === key) { $('rail').append(...rest.flat()); if (same) $('rail').scrollTop = top } },
    err => { if (shown === key) $('rail').append(h('p', {}, 'Could not load the rest: ' + err.message)) })
}

// thumb draws the beginning of a file as it looks from afar.
function thumb(file) {
  const canvas = h('canvas', { width: 60, height: 72, 'aria-hidden': 'true' })
  const c = canvas.getContext('2d')
  c.fillStyle = theme.raised
  c.fillRect(0, 0, 60, 72)
  c.fillStyle = theme.byLanguage ? languageColour(file.language) : ageColour(Math.max(.3, newness(present() - file.times[0])))
  for (let i = 0; i < Math.min(file.ink.length, 32 * CELLS); i++) {
    c.globalAlpha = Math.min(1, file.ink[i] / 120)
    c.fillRect(4 + i % CELLS * 3.25, 4 + Math.floor(i / CELLS) * 2, 3.25, 1.5)
  }
  return canvas
}
const folderOf = file => file.path.split('/').slice(0, -1).join('/')
const whereIs = file => file.repo.name + (folderOf(file) && '/' + folderOf(file))
const fileRow = (file, note, onclick = () => go({ repo: file.repo.id, file: file.path })) =>
  row(file.path.split('/').at(-1), whereIs(file), note, onclick, thumb(file))

function homeRail() {
  const latest = files.toSorted((a, b) => b.times[0] - a.times[0]).slice(0, 40)
  if (!latest.length) return fill('empty', [])
  const lines = files.reduce((sum, file) => sum + file.lines, 0)
  const ages = h('div', { class: 'ages' })
  ages.style.background = `linear-gradient(90deg in oklab, ${theme.age.join()})`
  fill(`home list ${latest[0].id} ${latest[0].times[0]} ${files.length} ${Math.floor(Date.now() / 60000)}`, [
    h('p', {}, `${count(files.length, 'file')} in ${count(repos.length, 'repository', 'repositories')}, ${number.format(lines)} lines. ${theme.byLanguage ? 'Colour shows the language, brightness when a file last changed.' : 'Colour shows when a file last changed.'}`),
    ages,
    h('div', { class: 'scale' }, ['A year', '3 months', '3 weeks', '3 days', 'Now'].map(text => h('span', {}, text))),
    h('h2', {}, 'Latest changes'),
    latest.map(file => {
      const button = fileRow(file, ago(file.times[0]))
      button.classList.toggle('new', Boolean(file.flash) && performance.now() - file.flash < 60000)
      return button
    }),
  ])
}

const pairRow = pair => row(pair.to.name, `used by ${pair.from.name}`, number.format(pair.count), () => go({ view: 'links', repo: pair.from.id, to: pair.to.id }))

function linksRail() {
  fill(`links ${pairs.length}`, [
    h('p', {}, 'An arc leads from a repository to one it uses, where it is brightest. The thicker, the more endpoints and packages. Point at a name or an arc to follow it.'),
    h('h2', {}, 'Strongest links'),
    pairs.length ? pairs.slice(0, 40).map(pairRow) : h('p', {}, 'No repository calls an endpoint or imports a package of another one.'),
  ])
}

function pairRail({ from, to, names, count: n }) {
  const open = (file, line) => () => go({ repo: file.repo.id, file: file.path, line })
  fill(`pair ${from.id} ${to.id} ${n}`, [
    h('h1', {}, `${from.name} uses ${to.name}`),
    h('p', {}, `${count(n, 'endpoint or package', 'endpoints and packages')}. Requests are matched by path, so a few may belong elsewhere.`),
    [...names.values()].slice(0, 120).map(link => [
      h('h2', {}, link.name),
      fileRow(link.from, 'uses it', open(link.from, link.fromLine)),
      fileRow(link.to, 'has it', open(link.to, link.toLine)),
    ]).flat(),
  ])
}

// marks returns text with the words looked for marked.
function marks(text) {
  const parts = []
  const lower = text.toLowerCase()
  let at = 0
  while (at < text.length) {
    const next = words.map(word => [lower.indexOf(word, at), word.length]).filter(([i]) => i >= 0).sort((a, b) => a[0] - b[0])[0]
    if (!next) break
    parts.push(text.slice(at, next[0]), h('mark', {}, text.slice(next[0], next[0] + next[1])))
    at = next[0] + next[1]
  }
  return [...parts, text.slice(at)]
}

function resultRail() {
  const again = text => h('button', { type: 'button', class: 'word', onclick: () => { $('query').value = text; search(text) } }, text)
  fill(`results ${query} ${hits.length}`, [
    meant.instead ? h('p', {}, 'No code says that exactly. Searched for ', h('span', { class: 'word' }, meant.instead), ' instead.') : [],
    meant.suggestion ? h('p', {}, 'Did you mean ', again(meant.suggestion), '?') : [],
  ], async () => {
    const results = await getJSON('/v1/search?limit=20&q=' + encodeURIComponent(query))
    const seen = new Set()
    const rest = (results || []).flatMap(result => {
      const file = byID.get(result.doc_id)
      if (!file || seen.has(file)) return []
      seen.add(file)
      const lines = result.content.replaceAll('\t', '    ').split('\n')
      const first = Math.max(0, lines.findIndex(line => words.some(word => line.toLowerCase().includes(word))))
      return h('button', { type: 'button', class: 'result', onclick: () => go({ repo: file.repo.id, file: file.path, line: result.line + first }) },
        file.path.split('/').at(-1), h('em', {}, h('bdi', {}, whereIs(file))),
        h('pre', {}, lines.slice(first, first + 3).map(line => h('div', {}, marks(line.trimEnd() || ' ')))))
    })
    return [h('h2', {}, rest.length ? 'Best files' : 'Nothing found'), ...rest]
  })
}

function repoRail(repo) {
  const languages = new Map()
  for (const file of repo.files) languages.set(file.language, (languages.get(file.language) || 0) + file.lines)
  const latest = repo.files.toSorted((a, b) => b.times[0] - a.times[0]).slice(0, 8)
  const lines = repo.files.reduce((sum, file) => sum + file.lines, 0)
  const [uses, usedBy] = [pairs.filter(pair => pair.from === repo), pairs.filter(pair => pair.to === repo)]
  const list = (title, own, side) => (own.length ? [h('h2', {}, title), ...own.slice(0, 12).map(pair =>
    row(pair[side].name, '', count(pair.count, 'link'), () => go({ view: 'links', repo: pair.from.id, to: pair.to.id })))] : [])
  fill(`repo ${repo.id} ${lines} ${latest[0]?.times[0]} ${pairs.length}`, [
    h('h1', {}, repo.name),
    h('p', {}, repo.path),
    h('p', {}, `${count(repo.files.length, 'file')}, ${count(lines, 'line')}`),
    repo.status === 'failed' ? h('p', { role: 'alert' }, 'The last indexing failed. Try again below.') : [],
    list('Uses', uses, 'to'),
    list('Used by', usedBy, 'from'),
    h('h2', {}, 'Latest changes'),
    latest.map(file => fileRow(file, ago(file.times[0]))),
    h('h2', {}, 'Languages'),
    [...languages].sort((a, b) => b[1] - a[1]).slice(0, 8).map(([name, n]) =>
      h('div', { class: 'row' }, h('i', { class: 'swatch', colour: languageColour(name) }), h('span', {}, name || 'Other files'), h('small', {}, count(n, 'line')))),
  ], async () => {
    const hubs = await getJSON(`/v1/repos/${repo.id}/hubs`)
    const open = path => () => go({ repo: repo.id, file: path })
    return [
      ...(hubs.length ? [h('h2', {}, 'Most connected files'), ...hubs.slice(0, 8).map(hub => row(hub.path, '', count(hub.links, 'link'), open(hub.path)))] : []),
      h('div', { class: 'actions' },
        h('button', { type: 'button', onclick: event => reindex(repo, event.currentTarget) }, 'Index again'),
        h('button', { type: 'button', onclick: () => askRemove(repo) }, 'Remove')),
    ]
  })
}

function fileRail(file) {
  const { repo } = file
  const cross = crossLinks(file)
  fill(`file ${file.id} ${file.hash} ${cross.length}`, [
    h('button', { type: 'button', class: 'back', onclick: () => go({ repo: repo.id }) }, repo.name),
    h('h1', {}, file.path.split('/').at(-1)),
    h('p', {}, folderOf(file)),
    h('p', {}, `${count(file.lines, 'line')}, changed ${ago(file.times[0])}, ${count(file.times.length, 'time')} in all`),
  ], async () => {
    const links = await linksOf(file)
    const list = (title, entries) => (entries.length ? [h('h2', {}, title), ...entries] : [])
    const byPath = new Map(repo.files.map(f => [f.path, f]))
    const how = { imports: 'imported', references: 'called' }
    const inside = entries => entries.filter(link => byPath.has(link.path)).slice(0, 40).map(link => fileRow(byPath.get(link.path), how[link.kind] || count(link.times, 'time')))
    const outside = cross.slice(0, 40).map(link => {
      const target = byID.get(link.to)
      return row(link.name, `${target.repo.name}/${target.path}`, link.uses ? 'has it' : 'uses it', () => go({ repo: target.repo.id, file: target.path, line: link.line }), thumb(target))
    })
    const all = [...list('In other repositories', outside), ...list('Uses', inside(links.uses)), ...list('Used by', inside(links.usedBy)), ...list('Often changed together', inside(links.together))]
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
    stage.classList.toggle('dragging', travelled > 4)
    hover(null)
    if (view === 'wall') camera = { ...camera, x: camera.x - (place.x - before.x) / camera.zoom / share, y: camera.y - (place.y - before.y) / camera.zoom / share }
    return wake()
  }
  const tag = onTag(place.x, place.y)
  if (tags.length) wake()
  if (moving) return
  if (view === 'links') {
    const { repo, pair } = linkAt(place.x, place.y)
    stage.classList.toggle('pointing', Boolean(repo || pair))
    if (focused?.repo !== repo || focused?.pair !== pair) focus(repo, pair)
    hover(pair && { pair })
    return
  }
  const under = fileAt(repos, ...point(place.x, place.y))
  const close = under.file && under.file.scale * camera.zoom >= READING
  stage.classList.toggle('pointing', Boolean(tag || (under.repo && !close)))
  hover(under.repo && !close ? under : null)
})

/* What is under the pointer */

let hovered = null
let resting = 0
function hover(under) {
  const same = under && hovered?.file === under.file && hovered?.repo === under.repo && hovered?.pair === under.pair
  hovered = under || null
  if (!same) {
    clearTimeout(resting)
    if (view === 'wall') focus(null)
    if (under?.file) resting = setTimeout(() => { focusFile(under.file); textOf(under.file) }, 130)
  }
  showTip()
}

// showTip tells what the pointer is on, with the code around that line.
function showTip() {
  $('tip').hidden = !hovered || !pointer
  if ($('tip').hidden) return
  const { repo, file, line, pair } = hovered
  if (pair) $('tip').replaceChildren(h('p', {}, `${pair.from.name} uses ${pair.to.name}`), h('p', {}, count(pair.count, 'endpoint or package', 'endpoints and packages')))
  else if (!file) $('tip').replaceChildren(h('p', {}, repo.name), h('p', {}, count(repo.files.length, 'file')))
  else {
    const text = texts.get(file)
    const from = Math.max(0, Math.min((line || 1) - 5, file.lines - 9))
    const lines = text ? text.slice(from, from + 9) : []
    const indent = Math.min(...lines.filter(l => l.trim()).map(l => l.search(/\S/)), 40)
    $('tip').replaceChildren(h('p', {}, file.path), h('p', {}, `${repo.name}, changed ${ago(lastChange(file) ?? file.times[0])}`),
      lines.length ? h('pre', {}, lines.map((l, i) => h('div', { class: from + i + 1 === line ? 'here' : '' }, l.slice(indent, indent + 74)))) : '')
  }
  const box = $('tip')
  const beside = pointer.x + 18 + box.offsetWidth < width ? pointer.x + 18 : pointer.x - 18 - box.offsetWidth
  box.style.transform = `translate(${Math.max(0, beside)}px, ${Math.max(0, Math.min(pointer.y + 18, height - box.offsetHeight - 4))}px)`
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
  hover(null)
  if (view === 'links') {
    const { repo, pair } = linkAt(x, y)
    return go({ view: 'links', repo: pair?.from.id ?? repo?.id, to: pair?.to.id })
  }
  const { repo, file, line } = fileAt(repos, ...point(x, y))
  const close = file && file.scale * camera.zoom >= READING
  if (file) go({ repo: repo.id, file: file.path, line }, close)
  else if (repo) go({ repo: repo.id })
  if (close) { marked = { file, line }; wake() }
}
stage.addEventListener('pointerleave', () => { hover(null); focus(null); pointer = null })
stage.addEventListener('wheel', event => {
  event.preventDefault()
  const { x, y } = at(event)
  hover(null)
  zoomBy(Math.exp(-event.deltaY * (event.deltaMode ? 16 : 1) * (event.ctrlKey ? .01 : .0018)), x, y)
}, { passive: false })
stage.addEventListener('keydown', event => {
  const step = 90 / camera.zoom
  const [dx, dy] = { ArrowLeft: [-step, 0], ArrowRight: [step, 0], ArrowUp: [0, -step], ArrowDown: [0, step] }[event.key] || [0, 0]
  if (event.key === '+' || event.key === '=') zoomBy(1.4)
  else if (event.key === '-') zoomBy(1 / 1.4)
  else if ((dx || dy) && view === 'wall') {
    event.preventDefault()
    flight = null
    camera = { ...camera, x: camera.x + dx, y: camera.y + dy }
    wake()
  }
})

$('home').onclick = () => go({})
for (const button of $('views').children) button.onclick = () => go({ view: button.dataset.view === 'links' ? 'links' : '' })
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
  // On a phone the keyboard takes height away, which must not move everything.
  if (files.length && (width !== built[0] || (height !== built[1] && !narrow.matches))) {
    remember()
    build(home)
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
  setView('wall')
  await document.fonts.load('400 12px "Martian Mono"')
  changedAt = (await getJSON('/v1/changes')).time
  await loadWall()
  say(files.length ? '' : empty())
  let settling = 0
  new ResizeObserver(() => {
    clearTimeout(settling)
    settling = setTimeout(resize, 120)
  }).observe(stage)
  render()
  if (location.hash.length > 1) return setTimeout(watch, 1500)
  if (files.length && !calm.matches) replay()
  setTimeout(watch, 1500)
}
start().catch(err => say('The wall cannot be shown: ' + err.message))
