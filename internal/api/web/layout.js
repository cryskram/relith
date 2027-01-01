// The wall shows every file as a tile, grouped by folder and repository. Inside
// a tile the code runs down one or more columns. Places are in pixels as seen
// when the whole wall fits the window; sizes inside a tile are in lines of code.

export const CHARS = 100                       // characters in a line
export const GUTTER = 3.2                      // width of the line numbers
export const WIDTH = CHARS * .4                // width of the text
export const COLUMN = GUTTER + WIDTH + .8
export const HEAD = 4                          // lines for the name of a file
export const CELLS = 16                        // cells of ink across the text, two lines high

const GAP = 10                                 // between repositories
const FOLDER_GAPS = [2.5, 1.2, .6]             // around folders, by depth

const inside = (box, x, y) => x >= box.x && x < box.x + box.w && y >= box.y && y < box.y + box.h

// squarify divides a rectangle among items, heaviest first, so that each gets
// its share of the area and is close to a square (Bruls, Huizing and van Wijk).
function squarify(items, x, y, w, h, put) {
  let total = items.reduce((sum, item) => sum + item.weight, 0)
  for (let i = 0; i < items.length;) {
    const side = Math.min(w, h)
    const share = w * h / total
    let sum = 0
    let worst = Infinity
    let end = i
    for (; end < items.length; end++) {
      const area = (sum + items[end].weight) * share
      const ratio = Math.max(side ** 2 * items[i].weight * share / area ** 2, area ** 2 / (side ** 2 * items[end].weight * share))
      if (ratio > worst) break
      worst = ratio
      sum += items[end].weight
    }
    const thick = sum * share / side
    let at = 0
    for (; i < end; i++) {
      const length = items[i].weight / sum * side
      if (w >= h) put(items[i], x, y + at, thick, length)
      else put(items[i], x + at, y, length, thick)
      at += length
    }
    if (w >= h) { x += thick; w -= thick } else { y += thick; h -= thick }
    total -= sum
  }
}

// foldersOf returns the tree of folders, where a folder that only holds another
// one is joined with it.
function foldersOf(files) {
  const root = { name: '', folders: new Map(), files: [] }
  for (const file of files) {
    let folder = root
    for (const name of file.path.split('/').slice(0, -1)) {
      if (!folder.folders.has(name)) folder.folders.set(name, { name, folders: new Map(), files: [] })
      folder = folder.folders.get(name)
    }
    folder.files.push(file)
  }
  const finish = folder => {
    while (folder !== root && !folder.files.length && folder.folders.size === 1) {
      const [only] = folder.folders.values()
      folder = { ...only, name: `${folder.name}/${only.name}` }
    }
    const items = [...[...folder.folders.values()].map(finish), ...folder.files.map(file => ({ file, weight: file.lines + 10 }))]
    return { name: folder.name, items: items.sort((a, b) => b.weight - a.weight), weight: items.reduce((sum, item) => sum + item.weight, 0) }
  }
  return finish(root)
}

// fit chooses the number of columns with which the lines of a file are largest.
export function fit(file) {
  let best = 0
  for (let n = 1; n < 200; n++) {
    const rows = Math.max(6, Math.ceil(file.lines / n))
    const scale = Math.min(file.w / (n * COLUMN), file.h / (HEAD + rows), file.repo.most)
    if (scale <= best) break
    best = scale
    file.rows = Math.max(rows, Math.floor(file.h / scale) - HEAD)
  }
  file.scale = best
}

// arrange gives every repository, folder and file its place.
export function arrange(repos, width, height) {
  const order = repos.filter(repo => repo.files.length)
  for (const repo of order) {
    repo.tree = foldersOf(repo.files)
    repo.weight = repo.tree.weight ** .74 // small ones stay visible
  }
  order.sort((a, b) => b.weight - a.weight)
  squarify(order, 0, 0, width + GAP, height + GAP, (repo, x, y, w, h) => {
    Object.assign(repo, { x, y, w: w - GAP, h: h - GAP, folders: [] })
    // Large names are wide letters, small ones narrow.
    const size = Math.min(58, Math.sqrt(repo.w * repo.h) * .105, repo.h * .3)
    repo.wide = size > 16 && repo.w > size * repo.name.length * .8
    repo.size = Math.max(8, Math.min(size, repo.w / (repo.name.length * (repo.wide ? .8 : .56))))
    repo.top = repo.y + repo.size * 1.3
    const tall = repo.y + repo.h - repo.top
    repo.most = Math.sqrt(repo.w * tall / (repo.tree.weight * COLUMN)) * 1.5
    const lay = (folder, fx, fy, fw, fh, depth) => squarify(folder.items, fx, fy, fw, fh, (item, ix, iy, iw, ih) => {
      if (item.file) {
        Object.assign(item.file, { x: ix, y: iy, w: iw, h: ih })
        fit(item.file)
        return
      }
      const gap = Math.min(FOLDER_GAPS[depth] ?? .3, .05 * Math.min(iw, ih))
      if (depth < 3) repo.folders.push({ name: item.name, depth, x: ix, y: iy, w: iw, h: ih })
      lay(item, ix + gap, iy + gap, iw - 2 * gap, ih - 2 * gap, depth + 1)
    })
    lay(repo.tree, repo.x, repo.top, repo.w, tall, 0)
    delete repo.tree
  })
}

// position returns where a line of a file is: the left edge of its column and
// its top. Lines are counted from 0, negative ones belong to the file's name.
export function position(file, line) {
  const column = Math.max(0, Math.floor(line / file.rows))
  return [file.x + column * COLUMN * file.scale, file.y + (HEAD + line - column * file.rows) * file.scale]
}

// fileAt returns the repository, file and line at a point of the wall.
export function fileAt(repos, x, y) {
  const repo = repos.find(r => r.files.length && inside(r, x, y))
  const file = repo?.files.find(f => inside(f, x, y))
  if (!file) return { repo }
  const row = Math.floor((y - file.y) / file.scale) - HEAD
  const line = Math.floor((x - file.x) / file.scale / COLUMN) * file.rows + row
  return { repo, file, line: row >= 0 && line < file.lines ? line + 1 : 0 }
}

// arrangeLinks lists the repositories below each other, connected ones close
// together, so that arcs beside them can show the links. from and to of a pair
// are repositories, count is the strength of the link.
export function arrangeLinks(repos, pairs, width, height) {
  const near = new Map(repos.map(repo => [repo, []]))
  for (const { from, to, count } of pairs) {
    near.get(from).push([to, Math.sqrt(count)])
    near.get(to).push([from, Math.sqrt(count)])
  }
  const order = repos.filter(repo => repo.files.length).sort((a, b) => b.weight - a.weight)
  for (let round = 0; round < 12; round++) {
    const at = new Map(order.map((repo, i) => [repo, i]))
    const pull = repo => {
      const others = near.get(repo)
      if (!others.length) return order.length * 2
      const sum = others.reduce((all, [, n]) => all + n, 0)
      return .4 * at.get(repo) + .6 * others.reduce((all, [other, n]) => all + at.get(other) * n, 0) / sum
    }
    const wanted = new Map(order.map(repo => [repo, pull(repo)]))
    order.sort((a, b) => wanted.get(a) - wanted.get(b))
  }
  const small = width < 640
  const start = small ? 150 : 262 // where the arcs begin
  const block = small ? 16 : 40
  const all = order.reduce((sum, repo) => sum + repo.weight ** .5, 0)
  const least = Math.min(13, height / Math.max(1, order.length) * .8)
  const free = height - least * order.length
  let y = 0
  for (const repo of order) {
    const h = least + free * repo.weight ** .5 / all
    const tall = repo.y + repo.h - repo.top
    const shrink = Math.min((h - 2) / tall, block / repo.w)
    repo.row = { y, h, shrink, x: start - repo.w * shrink, top: y + (h - tall * shrink) / 2, size: Math.min(small ? 11 : 17, h * .78), middle: y + h / 2 }
    y += h
  }
  const longest = Math.max(1, ...pairs.map(({ from, to }) => Math.abs(from.row.middle - to.row.middle)))
  return { start, block, longest, right: width - 8 }
}

// rowPlace returns the place of a file in the list of arrangeLinks.
export const rowPlace = ({ repo, x, y, w, h }) => {
  const { row } = repo
  return [row.x + (x - repo.x) * row.shrink, row.top + (y - repo.top) * row.shrink, w * row.shrink, h * row.shrink]
}
