// The wall is a sheet of columns, measured in lines of code. Repositories fill
// rows, large ones first. A file runs down a column and goes on in the next.

export const CHARS = 100                // characters in a line
export const COLUMN = CHARS * .4 + 2.4  // width of a column with the space after it
export const HEAD = 4                   // lines for the name of a file
export const CELLS = 16                 // cells of ink across a column, two lines high
const GAP = 3                           // columns between repositories
const ROWS = [2, 4, 6, 9, 12, 20]       // repositories in the first rows, the last one repeats

// first finds the smallest number from low for which ok holds.
function first(low, ok) {
  let high = Math.max(1, low)
  while (!ok(high)) high *= 2
  while (low < high) {
    const middle = (low + high) >> 1
    if (ok(middle)) high = middle
    else low = middle + 1
  }
  return low
}

const even = n => n + n % 2

// arrange gives every file a start in its repository, with some room to grow so
// that small edits move nothing, and every repository its columns.
export function arrange(repos, aspect) {
  for (const repo of repos) {
    repo.length = 0
    for (const file of repo.files) {
      file.start = repo.length
      file.room = even(Math.ceil((file.lines + 2) * 1.04)) + HEAD
      repo.length += file.room
    }
  }
  const order = [...repos].sort((a, b) => b.length - a.length)
  const rows = []
  for (let i = 0; i < order.length;) {
    let n = Math.max(1, Math.round(ROWS[Math.min(rows.length, ROWS.length - 1)] * Math.min(1, aspect / 1.6)))
    if (order.length - i - n < n / 3) n = order.length - i
    rows.push(order.slice(i, i + n))
    i += n
  }
  const all = order.reduce((sum, repo) => sum + repo.length, 0)
  const band = even(Math.max(8, Math.ceil(Math.sqrt(all * COLUMN / aspect) * .036)))

  const place = (width, keep) => {
    let y = 0
    for (const row of rows) {
      const free = width - (row.length - 1) * GAP
      const columns = height => row.reduce((sum, repo) => sum + Math.max(1, Math.ceil(repo.length / height)), 0)
      const height = 2 * first(10, half => columns(2 * half) <= free)
      if (keep) {
        let x = 0
        const spare = free - columns(height)
        row.forEach((repo, k) => {
          const n = Math.max(1, Math.ceil(repo.length / height))
          Object.assign(repo, { column: x + Math.floor(spare * k / Math.max(1, row.length - 1)), y: y + band, columns: n, height })
          x += n + GAP
        })
      }
      y += height + band + even(Math.ceil(band / 4))
    }
    return y
  }
  const least = Math.max(1, ...rows.map(row => row.length * (1 + GAP)))
  const width = first(least, w => w * COLUMN >= aspect * place(w))
  return { columns: width, width: width * COLUMN, height: Math.max(2, place(width, true)), band }
}

// position returns where a line of a file is, counted from the file's name.
export function position(file, line) {
  const { repo } = file
  const at = file.start + line
  return [(repo.column + Math.floor(at / repo.height)) * COLUMN, repo.y + at % repo.height]
}

// pieces cuts a file where it goes on in another column.
export function pieces(file) {
  const found = []
  const { height } = file.repo
  const length = file.lines + HEAD
  for (let line = 0; line < length;) {
    const n = Math.min(length - line, height - (file.start + line) % height)
    found.push({ file, line, n, at: position(file, line) })
    line += n
  }
  return found
}

// fileAt returns the repository, file and line at a point of the wall.
export function fileAt(repos, x, y, band) {
  const repo = repos.find(r => x >= r.column * COLUMN && x < (r.column + r.columns) * COLUMN && y >= r.y - band && y < r.y + r.height)
  if (!repo || y < repo.y || !repo.files.length) return { repo }
  const at = Math.floor(x / COLUMN - repo.column) * repo.height + Math.floor(y - repo.y)
  let low = 0
  let high = repo.files.length - 1
  while (low < high) {
    const middle = (low + high + 1) >> 1
    if (repo.files[middle].start <= at) low = middle
    else high = middle - 1
  }
  const file = repo.files[low]
  return at < file.start + file.lines + HEAD ? { repo, file, line: Math.max(0, at - file.start - HEAD + 1) } : { repo }
}
