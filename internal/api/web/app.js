'use strict'

const COLOURS = {
  Go: '#54c1b0', TypeScript: '#6fb7c9', JavaScript: '#efd24a', Python: '#e6bf45', Java: '#e0685a',
  Rust: '#e8743b', Kotlin: '#b58ad6', Swift: '#f08a5d', C: '#9fb0b5', 'C++': '#83c5d8', 'C#': '#8fc46b',
  Ruby: '#d9566b', PHP: '#a59ad9', Dart: '#5cc3dd', HTML: '#dd6f62', CSS: '#c98bc0', SCSS: '#d897b9',
  Vue: '#62c492', Svelte: '#ee7f55', Shell: '#a9c35b', SQL: '#a8a59a', Lua: '#8f9fd0', Markdown: '#dedbd0',
  JSON: '#cbb98c', YAML: '#df9aa0', TOML: '#bf957a', XML: '#aea3c4',
}
const OTHER = '#7d7d7a'
const WHITE = [1, 1, 1]
const AMBER = [1, .74, .27]

const MAX_HITS = 200
const SHOWN_HITS = 50
const VIEWER_LINES = 3000
const VIEWER_COLUMNS = 1000

const $ = id => document.getElementById(id)
const calm = matchMedia('(prefers-reduced-motion: reduce)')

// h builds an element. Text always goes in as text, never as HTML: names, paths
// and code come from indexed repositories.
function h(tag, props = {}, ...children) {
  const el = document.createElement(tag)
  for (const [key, value] of Object.entries(props)) {
    if (value === undefined || value === false) continue
    if (key.startsWith('--')) el.style.setProperty(key, value)
    else if (key.startsWith('on')) el.addEventListener(key.slice(2), value)
    else el.setAttribute(key, value === true ? '' : value)
  }
  el.append(...children.flat())
  return el
}

async function getJSON(path) {
  const res = await fetch(path)
  const body = await res.json()
  if (!res.ok) throw new Error(body.error || res.statusText)
  return body
}

const number = new Intl.NumberFormat('en')
const count = (n, noun) => `${number.format(n)} ${noun}${n === 1 ? '' : 's'}`

function size(bytes) {
  if (bytes < 1e3) return `${bytes} B`
  if (bytes < 1e6) return `${Math.round(bytes / 1e3)} kB`
  return `${(bytes / 1e6).toFixed(bytes < 1e7 ? 1 : 0)} MB`
}

function ago(date) {
  const minutes = Math.round((Date.now() - new Date(date)) / 60000)
  if (minutes < 1) return 'just now'
  const relative = new Intl.RelativeTimeFormat('en', { numeric: 'auto' })
  if (minutes < 60) return relative.format(-minutes, 'minute')
  if (minutes < 1440) return relative.format(-Math.round(minutes / 60), 'hour')
  return relative.format(-Math.round(minutes / 1440), 'day')
}

const colourOf = language => COLOURS[language] || OTHER
const languageName = language => language || 'Other files'

// The address holds what is shown, so back, reload and bookmarks work.
const state = () => new URLSearchParams(location.hash.slice(1))

function go(params) {
  location.hash = new URLSearchParams(Object.entries(params).filter(([, v]) => v)).toString()
}

/* Data */

let repos = []        // with files: [path, language, bytes, link][] and index: path to position
let lastOverview = ''
let online = true

async function load() {
  try {
    const res = await fetch('/v1/overview')
    if (!res.ok) throw new Error(res.statusText)
    const body = await res.text()
    if (body !== lastOverview) {
      const files = await getJSON('/v1/files')
      lastOverview = body
      repos = JSON.parse(body).map(repo => {
        const own = files[repo.id] || []
        return { ...repo, files: own, index: new Map(own.map((f, i) => [f[0], i])), bytes: own.reduce((sum, f) => sum + f[2], 0) }
      }).sort((a, b) => b.files.length - a.files.length)
      drawKey()
      arrange()
      render()
    }
    online = true
  } catch {
    online = false
  }
  drawStatus()
}

/* Field: one point per file, one cloud per repository */

let points = []        // { repo, i, x, y, z, state }, in drawing order
let clouds = []        // { repo, x, y, z, r, first }
let extent = 1         // radius of everything
let hover = null       // a point
let litLanguage = ''
let matches = null     // Map of repository id to Set of paths, while searching
let traces = null      // { repo, from, uses, usedBy }

const PITCH = .62
const camera = { yaw: .5, pitch: PITCH, distance: 1, x: 0, y: 0, z: 0, shift: 0 } // shift moves the picture up
const FOCAL = 1.7
let drifting = !calm.matches // a slow turn, until someone takes over
let flight = null
let frameRequested = false

// hash gives a stable pseudo-random generator per text, so that a file keeps
// its place in the field.
function hash(text) {
  let state = 2166136261
  for (let i = 0; i < text.length; i++) state = Math.imul(state ^ text.charCodeAt(i), 16777619)
  return () => {
    state = Math.imul(state ^ (state >>> 15), 2246822507) + 0x9e3779b9 | 0
    return ((state ^ (state >>> 13)) >>> 0) / 4294967296
  }
}

function direction(text) {
  const random = hash(text)
  const y = random() * 2 - 1
  const angle = random() * Math.PI * 2
  const flat = Math.sqrt(1 - y * y)
  return [Math.cos(angle) * flat, y * .6, Math.sin(angle) * flat]
}

const parentOf = path => path.slice(0, Math.max(0, path.lastIndexOf('/'), path.lastIndexOf('\\')))

// place spreads the files of one repository around their folders, and folders
// around their parents.
function place(repo) {
  const entries = new Map() // folder to how many files and folders it holds
  const known = new Set()
  for (const [path] of repo.files) {
    for (let at = path; at && !known.has(at); at = parentOf(at)) {
      known.add(at)
      entries.set(parentOf(at), (entries.get(parentOf(at)) || 0) + 1)
    }
  }
  const folders = new Map([['', { at: [0, 0, 0], reach: 1 }]])
  const folderAt = path => {
    if (!folders.has(path)) {
      const parent = folderAt(parentOf(path))
      // A folder that is all its parent holds, as in src/main/java, is no step.
      const step = direction(repo.name + path)
      folders.set(path, entries.get(parentOf(path)) === 1 ? parent
        : { at: parent.at.map((v, k) => v + step[k] * parent.reach * .62), reach: parent.reach * .62 })
    }
    return folders.get(path)
  }
  return repo.files.map(([path]) => {
    const { at, reach } = folderAt(parentOf(path))
    const away = direction(path)
    const spread = (.1 + .5 * hash(path + repo.name)()) * (reach + .12)
    return at.map((v, k) => v + away[k] * spread)
  })
}

// arrange puts clouds side by side on a plane, large ones in the middle, and
// files that share folders near each other within their cloud.
function arrange() {
  clouds = []
  points = []
  for (const repo of repos) {
    const r = 4 * Math.sqrt(repo.files.length + 6)
    let x = 0
    let z = 0
    for (let step = 0; clouds.some(c => Math.hypot(c.x - x, c.z - z) < c.r + r + 14); step++) {
      const reach = 3.2 * Math.sqrt(step)
      x = Math.cos(step * 2.39996) * reach
      z = Math.sin(step * 2.39996) * reach
    }
    const cloud = { repo, x, y: direction(repo.name)[1] * 60, z, r, first: points.length }
    clouds.push(cloud)
    repo.cloud = cloud
    const own = place(repo)
    // Centre the cloud and scale it so that all but stray files fill it.
    const centre = [0, 1, 2].map(k => own.reduce((sum, p) => sum + p[k], 0) / (own.length || 1))
    const reaches = own.map(p => Math.hypot(...p.map((v, k) => v - centre[k]))).sort((a, b) => a - b)
    const usual = reaches[Math.floor(reaches.length * .96)] || 1
    own.forEach((p, i) => {
      const from = p.map((v, k) => (v - centre[k]) / usual)
      const scale = r / Math.max(1, Math.hypot(...from))
      points.push({ repo, i, x: cloud.x + from[0] * scale, y: cloud.y + from[1] * scale, z: cloud.z + from[2] * scale })
    })
  }
  extent = Math.max(60, ...clouds.map(c => Math.hypot(c.x, c.z) + c.r))
  $('labels').replaceChildren(...clouds.map(cloud => {
    cloud.label = h('button', { type: 'button', tabindex: '-1', class: cloud.repo.status === 'failed' && 'failed', onclick: () => go({ repo: cloud.repo.id }) }, cloud.repo.name)
    return cloud.label
  }))
  for (const cloud of clouds) cloud.width = cloud.label.offsetWidth
  upload()
}

/* Drawing, on the graphics card */

const gl = $('field').getContext('webgl', { antialias: true, alpha: false })
const buffers = {}
let programs

const PROJECT = `
  uniform vec4 turn; uniform vec3 target; uniform vec2 lens; uniform float distance; uniform float shift;
  vec4 project(vec3 at) {
    vec3 p = at - target;
    vec2 a = vec2(p.x * turn.x - p.z * turn.y, p.x * turn.y + p.z * turn.x);
    float depth = a.y * turn.z - p.y * turn.w + distance;
    return vec4(a.x * lens.x, (p.y * turn.z + a.y * turn.w) * lens.y + shift * depth, depth * .5, depth);
  }`

function program(vertex, fragment) {
  const made = gl.createProgram()
  for (const [type, source] of [[gl.VERTEX_SHADER, vertex], [gl.FRAGMENT_SHADER, 'precision mediump float;' + fragment]]) {
    const shader = gl.createShader(type)
    gl.shaderSource(shader, source)
    gl.compileShader(shader)
    gl.attachShader(made, shader)
  }
  gl.linkProgram(made)
  if (!gl.getProgramParameter(made, gl.LINK_STATUS)) throw new Error(gl.getProgramInfoLog(made))
  return made
}

function setUp() {
  programs = {
    points: program(`attribute vec3 at; attribute vec4 colour; attribute float size; uniform float scale; varying vec4 shade;
      ${PROJECT}
      void main() {
        gl_Position = project(at);
        gl_PointSize = clamp(size * scale / gl_Position.w, scale * .0017, scale * .014);
        shade = colour;
      }`, `varying vec4 shade;
      void main() {
        float edge = 1. - smoothstep(.36, .5, distance(gl_PointCoord, vec2(.5)));
        gl_FragColor = vec4(shade.rgb, shade.a * edge);
      }`),
    lines: program(`attribute vec3 at; attribute vec4 colour; varying vec4 shade; ${PROJECT}
      void main() { gl_Position = project(at); shade = colour; }`, 'varying vec4 shade; void main() { gl_FragColor = shade; }'),
  }
  for (const name of ['points', 'threads', 'traces']) buffers[name] = { data: gl.createBuffer(), count: 0 }
  gl.enable(gl.BLEND)
  gl.blendFunc(gl.SRC_ALPHA, gl.ONE_MINUS_SRC_ALPHA)
}

function fillBuffer(name, values) {
  gl.bindBuffer(gl.ARRAY_BUFFER, buffers[name].data)
  gl.bufferData(gl.ARRAY_BUFFER, new Float32Array(values), gl.DYNAMIC_DRAW)
  buffers[name].count = values.length / 8
}

const rgb = Object.fromEntries([...Object.entries(COLOURS), ['', OTHER]].map(([name, hex]) =>
  [name, [1, 3, 5].map(k => parseInt(hex.slice(k, k + 2), 16) / 255)]))

function isLit(point) {
  const [path, language] = point.repo.files[point.i]
  if (matches) return Boolean(matches.get(point.repo.id)?.has(path))
  if (litLanguage) return language === litLanguage
  if (traces) return point.repo === traces.repo && (path === traces.from || traces.uses.has(path) || traces.usedBy.has(path))
  const chosen = state().get('repo')
  return !chosen || String(point.repo.id) === chosen
}

// upload sends what is lit, and how, to the graphics card. Every vertex is
// position, colour with opacity, and size.
function upload() {
  if (!gl) return
  const special = Boolean(matches || litLanguage || traces)
  const dots = []
  const threads = []
  for (const point of points) {
    point.lit = isLit(point)
    const [path, language, bytes] = point.repo.files[point.i]
    const selected = traces && point.repo === traces.repo && path === traces.from
    const colour = selected ? WHITE : rgb[language] || rgb['']
    const size = (selected ? 2.5 : 1) * (1.5 + Math.min(2.2, Math.log10(bytes + 1) * .42)) * (special && point.lit ? 1.7 : 1)
    dots.push(point.x, point.y, point.z, ...colour, point.lit ? 1 : .16, size)
  }
  for (const point of points) {
    const link = point.repo.files[point.i][3]
    const target = link >= 0 && points[point.repo.cloud.first + link]
    if (!target || (special && !(point.lit && target.lit))) continue
    const colour = rgb[point.repo.files[point.i][1]] || rgb['']
    const opacity = point.lit ? .2 : .035
    threads.push(point.x, point.y, point.z, ...colour, opacity, 0, target.x, target.y, target.z, ...colour, opacity, 0)
  }
  const bright = []
  if (traces) {
    const pointAt = path => points[traces.repo.cloud.first + traces.repo.index.get(path)]
    const from = pointAt(traces.from)
    for (const [paths, colour] of [[traces.usedBy, AMBER], [traces.uses, WHITE]]) {
      for (const path of paths) {
        const to = pointAt(path)
        if (from && to) bright.push(from.x, from.y, from.z, ...colour, .85, 0, to.x, to.y, to.z, ...colour, .3, 0)
      }
    }
  }
  fillBuffer('points', dots)
  fillBuffer('threads', threads)
  fillBuffer('traces', bright)
  redraw()
}

function lens() {
  const { clientWidth: width, clientHeight: height } = $('field')
  const short = Math.min(width, height)
  return { width, height, covered: matchMedia('(max-width: 900px)').matches ? 0 : $('key').offsetHeight + $('status').offsetHeight, x: FOCAL * short / width, y: FOCAL * short / height, short }
}

// project is the same calculation as in the shader, for labels and pointing.
function project(at, view) {
  const [cy, sy, cp, sp] = [Math.cos(camera.yaw), Math.sin(camera.yaw), Math.cos(camera.pitch), Math.sin(camera.pitch)]
  const x = at.x - camera.x
  const y = at.y - camera.y
  const z = at.z - camera.z
  const across = x * cy - z * sy
  const away = x * sy + z * cy
  const depth = away * cp - y * sp + camera.distance
  return {
    x: (1 + across * view.x / depth) * view.width / 2,
    y: (1 - camera.shift - (y * cp + away * sp) * view.y / depth) * view.height / 2,
    depth,
  }
}

function drawBuffer(name, kind, mode) {
  const { data, count } = buffers[name]
  if (!count) return
  const used = programs[kind]
  gl.useProgram(used)
  gl.bindBuffer(gl.ARRAY_BUFFER, data)
  for (const [attribute, length, offset] of [['at', 3, 0], ['colour', 4, 3], ['size', 1, 7]]) {
    const place = gl.getAttribLocation(used, attribute)
    if (place < 0) continue
    gl.enableVertexAttribArray(place)
    gl.vertexAttribPointer(place, length, gl.FLOAT, false, 32, offset * 4)
  }
  const view = lens()
  const uniform = key => gl.getUniformLocation(used, key)
  gl.uniform4f(uniform('turn'), Math.cos(camera.yaw), Math.sin(camera.yaw), Math.cos(camera.pitch), Math.sin(camera.pitch))
  gl.uniform3f(uniform('target'), camera.x, camera.y, camera.z)
  gl.uniform2f(uniform('lens'), view.x, view.y)
  gl.uniform1f(uniform('distance'), camera.distance)
  gl.uniform1f(uniform('shift'), camera.shift)
  if (kind === 'points') gl.uniform1f(uniform('scale'), view.short * devicePixelRatio)
  gl.drawArrays(mode, 0, count)
}

function redraw() {
  if (frameRequested || !gl) return
  frameRequested = true
  requestAnimationFrame(now => {
    frameRequested = false
    if (flight) fly(now)
    else if (drifting) camera.yaw += .0006
    gl.viewport(0, 0, $('field').width, $('field').height)
    gl.clearColor(0, 0, 0, 1)
    gl.clear(gl.COLOR_BUFFER_BIT)
    drawBuffer('threads', 'lines', gl.LINES)
    drawBuffer('traces', 'lines', gl.LINES)
    drawBuffer('points', 'points', gl.POINTS)
    placeLabels()
    if (flight || (drifting && !document.hidden)) redraw()
  })
}

// placeLabels names clouds from the most to the least important and leaves out
// names that would cover one already shown.
function placeLabels() {
  const view = lens()
  const chosen = state().get('repo')
  const taken = []
  const rank = cloud => (String(cloud.repo.id) === chosen ? Infinity : cloud === hover?.repo.cloud ? 1e9 : cloud.r)
  for (const cloud of [...clouds].sort((a, b) => rank(b) - rank(a))) {
    const top = project({ x: cloud.x, y: cloud.y + cloud.r * .62, z: cloud.z }, view)
    const box = { x: top.x - cloud.width / 2, y: top.y - 20, w: cloud.width, h: 20 }
    const hidden = top.depth < 10 || box.x < 0 || box.x + box.w > view.width || box.y < 0 || box.y > view.height - 20 ||
      taken.some(t => box.x < t.x + t.w + 4 && t.x < box.x + box.w + 4 && box.y < t.y + t.h && t.y < box.y + box.h)
    cloud.label.hidden = hidden
    if (hidden) continue
    taken.push(box)
    cloud.label.style.transform = `translate(${Math.round(box.x)}px, ${Math.round(box.y)}px)`
    cloud.label.classList.toggle('faint', Boolean(chosen) && String(cloud.repo.id) !== chosen)
    if (String(cloud.repo.id) === chosen) cloud.label.setAttribute('aria-current', 'true')
    else cloud.label.removeAttribute('aria-current')
  }
}

/* Moving around */

function flyTo(goal) {
  if (calm.matches) { Object.assign(camera, goal); redraw(); return }
  flight = { from: { ...camera }, goal, start: performance.now() }
  redraw()
}

function fly(now) {
  const t = Math.min(1, Math.max(0, (now - flight.start) / 900))
  const eased = t < .5 ? 4 * t ** 3 : 1 - (-2 * t + 2) ** 3 / 2
  for (const key of Object.keys(flight.goal)) camera[key] = flight.from[key] + (flight.goal[key] - flight.from[key]) * eased
  if (t === 1) flight = null
}

// everything finds the closest view that shows the whole plane, whichever way
// it is turned, above the language key.
function everything() {
  const view = lens()
  const [cp, sp] = [Math.cos(PITCH), Math.sin(PITCH)]
  const top = 44 // room for the names of the farthest clouds
  let distance = extent * .9
  let far, near
  for (;; distance *= 1.02) {
    if (distance <= extent * cp) continue
    far = extent * sp * view.y / (distance + extent * cp)
    near = -extent * sp * view.y / (distance - extent * cp)
    const wide = extent * view.x / Math.sqrt(distance ** 2 - (extent * cp) ** 2)
    if (wide < .96 && (far - near) * view.height / 2 < view.height - top - view.covered) break
  }
  const middle = (view.covered - top) / view.height
  return { x: 0, y: 0, z: 0, pitch: PITCH, distance, shift: middle - (far + near) / 2 }
}

let shownPlace = null

function visit(repo) {
  const place = repo ? repo.id : 'all'
  if (place === shownPlace) return
  shownPlace = place
  if (repo) drifting = false
  flyTo(repo ? { x: repo.cloud.x, y: repo.cloud.y, z: repo.cloud.z, distance: Math.max(repo.cloud.r * 2.9, 60), shift: lens().covered / lens().height } : everything())
}

function nearest(event) {
  const box = $('field').getBoundingClientRect()
  const view = lens()
  const [x, y] = [event.clientX - box.left, event.clientY - box.top]
  let best = null
  let closest = 11
  for (const point of points) {
    const at = project(point, view)
    if (at.depth < 1) continue
    const away = Math.hypot(at.x - x, at.y - y) + (point.lit ? 0 : 5)
    if (away < closest) { closest = away; best = point }
  }
  return best
}

const pointers = new Map()
let travelled = 0

$('field').addEventListener('pointerdown', event => {
  drifting = false
  flight = null
  travelled = 0
  pointers.set(event.pointerId, event)
  $('field').setPointerCapture(event.pointerId)
})
$('field').addEventListener('pointermove', event => {
  const before = pointers.get(event.pointerId)
  if (!before) {
    const found = nearest(event)
    if (found !== hover) { hover = found; $('field').classList.toggle('pointing', Boolean(found)); drawStatus(); redraw() }
    return
  }
  const [dx, dy] = [event.clientX - before.clientX, event.clientY - before.clientY]
  travelled += Math.abs(dx) + Math.abs(dy)
  if (pointers.size === 2) {
    const other = [...pointers.values()].find(p => p.pointerId !== event.pointerId)
    const apart = p => Math.hypot(p.clientX - other.clientX, p.clientY - other.clientY)
    zoom(apart(before) / Math.max(1, apart(event)))
  } else {
    camera.yaw -= dx * .005
    camera.pitch = Math.min(1.5, Math.max(-.2, camera.pitch + dy * .005))
  }
  pointers.set(event.pointerId, event)
  redraw()
})
for (const type of ['pointerup', 'pointercancel']) {
  $('field').addEventListener(type, event => {
    pointers.delete(event.pointerId)
    if (type === 'pointercancel' || travelled > 5) return
    const point = nearest(event)
    if (point) go({ repo: point.repo.id, file: point.repo.files[point.i][0] })
  })
}
$('field').addEventListener('pointerleave', () => { hover = null; drawStatus() })
$('field').addEventListener('wheel', event => {
  event.preventDefault()
  drifting = false
  flight = null
  zoom(Math.exp(event.deltaY * (event.deltaMode ? .03 : .0012)))
}, { passive: false })

function zoom(factor) {
  camera.distance = Math.min(extent * 4, Math.max(20, camera.distance * factor))
  redraw()
}

new ResizeObserver(() => {
  $('field').width = $('field').clientWidth * devicePixelRatio
  $('field').height = $('field').clientHeight * devicePixelRatio
  if (shownPlace === 'all' && !flight) Object.assign(camera, everything())
  redraw()
}).observe($('field'))
document.addEventListener('visibilitychange', redraw)
$('field').addEventListener('webglcontextlost', event => event.preventDefault())
$('field').addEventListener('webglcontextrestored', () => { setUp(); upload() })
if (gl) setUp()

function drawStatus() {
  const status = $('status')
  status.className = online ? '' : 'warn'
  if (!online) {
    status.textContent = 'Relith is not responding. Start it with relith serve; this page reconnects by itself.'
  } else if (!gl) {
    status.textContent = 'This browser has no 3D graphics (WebGL), so only the list is shown.'
  } else if (hover) {
    const { repo } = hover
    const [path, language, bytes] = repo.files[hover.i]
    status.textContent = `${repo.name}: ${path} (${language || 'other'}, ${size(bytes)})`
  } else {
    const files = repos.reduce((sum, r) => sum + r.files.length, 0)
    const bytes = repos.reduce((sum, r) => sum + r.bytes, 0)
    status.textContent = repos.length ? `${count(files, 'file')}, ${size(bytes)} in ${count(repos.length, 'repository').replace('repositorys', 'repositories')}. Each point is a file. Drag to turn, scroll to zoom.` : ''
  }
}

function drawKey() {
  const totals = new Map()
  for (const repo of repos) {
    for (const [, language] of repo.files) if (language in COLOURS) totals.set(language, (totals.get(language) || 0) + 1)
  }
  const languages = [...totals].sort((a, b) => b[1] - a[1]).slice(0, 12).map(([name]) => name)
  if (!languages.includes(litLanguage)) litLanguage = ''
  $('key').replaceChildren(...languages.map(name => h('button', {
    type: 'button', 'aria-pressed': String(name === litLanguage),
    onclick: () => { litLanguage = litLanguage === name ? '' : name; drawKey(); upload() },
  }, h('span', { class: 'dot', '--c': colourOf(name) }), name)))
}

/* What the address asks for */

let turn = 0 // counts selections, so that slow answers to old ones are dropped

async function render() {
  const mine = ++turn
  const params = state()
  const query = params.get('q') || ''
  if (document.activeElement !== $('query')) $('query').value = query
  const repo = repos.find(r => String(r.id) === params.get('repo'))
  matches = null
  traces = null
  if (repos.length) visit(query ? null : repo)
  upload()

  let content
  if (query) content = await searchPanel(query, mine)
  else if (repo && params.get('file')) content = await filePanel(repo, params.get('file'), mine)
  else if (repo) content = await repoPanel(repo)
  else content = overviewPanel()
  if (mine !== turn) return
  $('panel').replaceChildren(...content)
  $('panel').scrollTop = 0
  upload()
}

window.addEventListener('hashchange', render)

/* Panels */

// breakable lets a long path wrap after its slashes.
const breakable = path => path.split(/(?<=[\\/])/).flatMap(part => [part, h('wbr')])

function pathLabel(path) {
  const cut = parentOf(path) ? parentOf(path).length + 1 : 0
  return h('span', { class: 'path' }, h('b', {}, path.slice(cut)), ' ', h('small', {}, breakable(path.slice(0, cut))))
}

const fileRow = (repo, path, note = '') => h('li', {}, h('button', { type: 'button', onclick: () => go({ repo: repo.id, file: path }) },
  pathLabel(path), h('small', {}, note)))

function overviewPanel() {
  if (!repos.length) {
    return [h('h1', {}, 'No repositories yet'),
      h('p', {}, 'Add one from a terminal. Relith indexes it within seconds and keeps it up to date while it runs.'),
      h('pre', {}, 'relith repo add ~/path/to/project')]
  }
  const largest = repos[0].files.length || 1
  return [h('h1', {}, 'Repositories'),
    h('ul', { class: 'rows' }, repos.map(repo => h('li', {}, h('button', { type: 'button', onclick: () => go({ repo: repo.id }) },
      h('span', { class: 'path' }, h('b', {}, repo.name), repo.status === 'failed' ? h('span', { class: 'warn' }, ' failed') : ''),
      h('span', { class: 'bar' }, h('i', { '--d': repo.files.length / largest })),
      h('small', {}, number.format(repo.files.length))))))]
}

async function repoPanel(repo) {
  const problem = {
    failed: 'The last index run failed. Check that the folder still exists, then run relith index.',
    pending: 'Not indexed yet. Run relith index, or leave relith serve running.',
    indexing: 'Being indexed right now.',
  }[repo.status]
  let hubs = []
  let none = 'No links between files found.'
  try {
    hubs = await getJSON(`/v1/repos/${repo.id}/hubs`)
  } catch (err) {
    none = `The links could not be loaded: ${err.message}`
  }
  return [
    h('h1', {}, repo.name),
    h('p', { class: 'muted' }, breakable(repo.path)),
    h('p', {}, `${count(repo.files.length, 'file')}, ${size(repo.bytes)}`, repo.last_indexed_at ? `, indexed ${ago(repo.last_indexed_at)}` : ''),
    problem ? h('p', { class: 'warn' }, problem) : '',
    h('div', { class: 'actions' }, h('button', { type: 'button', class: 'action', onclick: () => askRemove(repo) }, 'Remove')),
    h('h2', {}, 'Languages'),
    h('div', { class: 'stack' }, repo.languages.map(l => h('i', { '--b': l.bytes, '--c': colourOf(l.name) }))),
    h('div', { class: 'languages' }, repo.languages.flatMap(l =>
      [h('span', { class: 'dot', '--c': colourOf(l.name) }), h('span', {}, languageName(l.name)), h('small', {}, size(l.bytes))])),
    h('h2', {}, 'Most connected files'),
    hubs.length ? h('ul', { class: 'rows' }, hubs.map(hub => fileRow(repo, hub.path, count(hub.links, 'link')))) : h('p', { class: 'muted' }, none),
  ]
}

async function filePanel(repo, path, mine) {
  const file = repo.files[repo.index.get(path)]
  const head = [
    h('h1', {}, path.split(/[\\/]/).pop()),
    h('p', { class: 'muted' }, breakable(path)),
    h('p', {}, file ? `${languageName(file[1])}, ${size(file[2])}, in ` : 'In ', h('a', { href: `#repo=${repo.id}` }, repo.name)),
    h('div', { class: 'actions' }, h('button', { type: 'button', class: 'action', onclick: () => openFile(repo.id, repo.name, path) }, 'Open file')),
  ]
  try {
    const links = await getJSON(`/v1/repos/${repo.id}/links?path=${encodeURIComponent(path)}`)
    // A file can be linked both by an import and by the calls behind it.
    const paths = list => new Set(list.map(l => l.path))
    const uses = paths(links.uses)
    const usedBy = paths(links.usedBy)
    if (mine === turn) traces = { repo, from: path, uses, usedBy }
    const list = (set, none) => (set.size ? h('ul', { class: 'rows' }, [...set].map(p => fileRow(repo, p))) : h('p', { class: 'muted' }, none))
    return [...head,
      h('h2', { class: 'used' }, 'Used by'), list(usedBy, 'No indexed file uses it.'),
      h('h2', { class: 'uses' }, 'Uses'), list(uses, 'It uses no other indexed file.')]
  } catch (err) {
    return [...head, h('p', { class: 'warn' }, `The links could not be loaded: ${err.message}`)]
  }
}

const queryWords = query => (query.toLowerCase().match(/[\p{L}\p{N}_]{2,}/gu) || []).filter(w => !['and', 'or', 'not', 'near', 'fts'].includes(w))

async function searchPanel(query, mine) {
  let hits
  try {
    hits = await getJSON(`/v1/search?limit=${MAX_HITS}&q=${encodeURIComponent(query)}`)
  } catch (err) {
    return [h('h1', {}, 'The search failed'), h('p', { class: 'warn' }, err.message)]
  }
  if (mine === turn) {
    matches = new Map()
    for (const hit of hits) {
      if (!matches.has(hit.repo_id)) matches.set(hit.repo_id, new Set())
      matches.get(hit.repo_id).add(hit.path)
    }
  }
  if (!hits.length) {
    return [h('h1', {}, 'No matches'),
      h('p', {}, 'Every word has to occur in the same piece of code. Try fewer words, or the start of a name.')]
  }
  const words = queryWords(query)
  const matched = hits.length === 1 ? '1 match' : `${hits.length === MAX_HITS ? 'First ' : ''}${hits.length} matches`
  return [h('h1', {}, matched),
    h('p', { class: 'muted' }, `In ${count(matches?.size || 0, 'repo')}, lit in the field.${hits.length > SHOWN_HITS ? ` The best ${SHOWN_HITS} are listed.` : ''}`),
    ...hits.slice(0, SHOWN_HITS).map(hit => {
      const lines = hit.content.replace(/\n+$/, '').split('\n')
      const found = Math.max(0, lines.findIndex(line => words.some(w => line.toLowerCase().includes(w))))
      const line = hit.line + found
      return h('button', { type: 'button', class: 'hit', onclick: () => openFile(hit.repo_id, hit.repo_name, hit.path, line) },
        pathLabel(hit.path), h('div', { class: 'muted' }, h('span', { class: 'dot', '--c': colourOf(hit.language) }), `${hit.repo_name}, line ${number.format(line)}`),
        codeBlock(outdent(lines.slice(found, found + 3)), line, words))
    })]
}

function outdent(lines) {
  const indents = lines.filter(l => l.trim()).map(l => l.match(/^\s*/)[0].length)
  return lines.map(l => l.slice(Math.min(...indents)))
}

function highlight(line, words) {
  if (!words.length) return [line]
  const pattern = new RegExp(`(${words.map(w => w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|')})`, 'giu')
  return line.split(pattern).map((part, i) => (i % 2 ? h('mark', {}, part) : part))
}

function codeBlock(lines, firstLine, words = [], target = 0) {
  return h('div', { class: 'code' }, lines.flatMap((line, i) => [
    h('span', { class: firstLine + i === target && 'target' }, String(firstLine + i)),
    h('code', {}, ...highlight(line, words), '\n'),
  ]))
}

let typing
$('query').addEventListener('input', () => {
  clearTimeout(typing)
  typing = setTimeout(() => {
    const query = $('query').value.trim()
    // One history entry per search, not one per letter.
    if (query && state().has('q')) { history.replaceState(null, '', '#' + new URLSearchParams({ q: query })); render() }
    else go({ q: query })
  }, 200)
})
$('search').addEventListener('submit', event => event.preventDefault())

/* File viewer */

async function openFile(repoID, repoName, path, line = 0) {
  $('viewer-path').textContent = path
  $('viewer-repo').textContent = repoName
  $('viewer-code').replaceChildren(h('p', { class: 'muted' }, 'Loading...'))
  if (!$('viewer').open) $('viewer').showModal()
  try {
    const res = await fetch(`/v1/repos/${repoID}/content?path=${encodeURIComponent(path)}`)
    if (!res.ok) throw new Error((await res.json()).error)
    const all = (await res.text()).replace(/\n$/, '').split('\n')
    const from = Math.max(0, Math.min(line - VIEWER_LINES / 2, all.length - VIEWER_LINES))
    const lines = all.slice(from, from + VIEWER_LINES)
      .map(text => (text.length > VIEWER_COLUMNS ? text.slice(0, VIEWER_COLUMNS) + ' ... (long line cut)' : text))
    $('viewer-code').replaceChildren(
      lines.length < all.length ? h('p', { class: 'muted' }, `Showing lines ${number.format(from + 1)} to ${number.format(from + lines.length)} of ${number.format(all.length)}.`) : '',
      codeBlock(lines, from + 1, [], line))
    $('viewer-code').querySelector('.target')?.scrollIntoView({ block: 'center' })
  } catch (err) {
    $('viewer-code').replaceChildren(h('p', { class: 'muted' }, `The file could not be opened: ${err.message}`))
  }
}

/* Removing */

function askRemove(repo) {
  $('confirm-title').textContent = `Remove ${repo.name} from Relith?`
  $('confirm-error').textContent = ''
  $('confirm-remove').onclick = async () => {
    try {
      const res = await fetch(`/v1/repos/${repo.id}`, { method: 'DELETE' })
      if (!res.ok) throw new Error((await res.text()) || res.statusText)
    } catch (err) {
      $('confirm-error').textContent = `It could not be removed: ${err.message}`
      return
    }
    $('confirm').close()
    go({})
    load()
  }
  $('confirm').showModal()
}

for (const button of document.querySelectorAll('[data-close]')) {
  button.addEventListener('click', () => button.closest('dialog').close())
}
for (const dialog of document.querySelectorAll('dialog')) {
  dialog.addEventListener('click', event => { if (event.target === dialog) dialog.close() })
}
document.addEventListener('keydown', event => {
  if (document.querySelector('dialog[open]')) return
  if (event.key === '/' && !event.ctrlKey && !event.metaKey && document.activeElement !== $('query')) {
    event.preventDefault()
    $('query').focus()
    $('query').select()
  }
  if (event.key === 'Escape') {
    $('query').value = ''
    $('query').blur()
    if (location.hash) go({})
  }
})

load()
setInterval(load, 5000)
