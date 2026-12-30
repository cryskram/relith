import { CELLS, COLUMN, HEAD, position } from './layout.js'
import { languageColour, rgb } from './themes.js'

// The graphics card draws the wall: one rectangle for each piece of a file,
// filled with its ink in the colour of its age.

const VERTEX = `#version 300 es
precision highp float; precision highp int;
layout(location = 0) in vec4 piece; // x, y, lines, number of the file
uniform vec3 camera; uniform vec2 size, world; uniform float column;
uniform sampler2D states, languages;
out vec2 at; flat out vec4 state; flat out vec3 language;
void main() {
  vec2 corner = vec2(gl_VertexID & 1, gl_VertexID >> 1);
  vec2 p = piece.xy + corner * vec2(column - 1.6, piece.z);
  int i = int(piece.w);
  state = texelFetch(states, ivec2(i % 256, i / 256), 0);
  language = texelFetch(languages, ivec2(i % 256, i / 256), 0).rgb;
  at = p / world;
  vec2 c = (p - camera.xy) * camera.z / size * 2.;
  gl_Position = vec4(c.x, -c.y, 0., 1.);
}`

const FRAGMENT = `#version 300 es
precision highp float;
in vec2 at; flat in vec4 state; flat in vec3 language; // newness, shown, flash, matches
uniform sampler2D ink; uniform vec3 age[5]; uniform vec3 paper, accent;
uniform float searching, reading, byLanguage;
out vec4 colour;
vec3 aged(float t) {
  t = clamp(t, 0., .9999) * 4.; int i = int(t);
  return mix(age[i], age[i + 1], fract(t));
}
void main() {
  if (state.g < .5) discard;
  float fresh = state.r;
  vec3 hue = aged(fresh);
  if (byLanguage > .5) hue = mix(mix(paper, language, .2 + .8 * smoothstep(0., .6, fresh)), vec3(1.), smoothstep(.8, 1., fresh) * .7);
  float dark = 1. - exp(-texture(ink, at).r * 5.2);
  float cover = .14 + .16 * fresh + dark * (.6 + .4 * fresh);
  cover *= mix(1., state.a > .5 ? .5 : .16, searching) * (1. - reading * .97);
  vec3 c = mix(paper, hue, clamp(cover, 0., 1.));
  colour = vec4(mix(c, accent, state.b * (.25 + .75 * dark) * (1. - reading * .8)), 1.);
}`

export function createPainter(canvas) {
  const gl = canvas.getContext('webgl2', { antialias: false, alpha: false })
  if (!gl) throw new Error('This page needs a browser with WebGL 2.')
  const program = gl.createProgram()
  for (const [type, source] of [[gl.VERTEX_SHADER, VERTEX], [gl.FRAGMENT_SHADER, FRAGMENT]]) {
    const shader = gl.createShader(type)
    gl.shaderSource(shader, source)
    gl.compileShader(shader)
    gl.attachShader(program, shader)
  }
  gl.linkProgram(program)
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) throw new Error(gl.getProgramInfoLog(program))
  gl.useProgram(program)
  const uniform = name => gl.getUniformLocation(program, name)
  const at = Object.fromEntries(['camera', 'size', 'world', 'column', 'age', 'paper', 'accent', 'searching', 'reading', 'byLanguage'].map(n => [n, uniform(n)]))
  const textures = ['ink', 'states', 'languages'].map((name, unit) => {
    const texture = gl.createTexture()
    gl.activeTexture(gl.TEXTURE0 + unit)
    gl.bindTexture(gl.TEXTURE_2D, texture)
    gl.uniform1i(uniform(name), unit)
    for (const side of [gl.TEXTURE_WRAP_S, gl.TEXTURE_WRAP_T]) gl.texParameteri(gl.TEXTURE_2D, side, gl.CLAMP_TO_EDGE)
    for (const filter of [gl.TEXTURE_MIN_FILTER, gl.TEXTURE_MAG_FILTER]) gl.texParameteri(gl.TEXTURE_2D, filter, unit ? gl.NEAREST : gl.LINEAR)
    return gl.TEXTURE0 + unit
  })
  gl.activeTexture(textures[0])
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR_MIPMAP_LINEAR)
  const sharp = gl.getExtension('EXT_texture_filter_anisotropic')
  if (sharp) gl.texParameterf(gl.TEXTURE_2D, sharp.TEXTURE_MAX_ANISOTROPY_EXT, 16)
  gl.pixelStorei(gl.UNPACK_ALIGNMENT, 1)
  gl.uniform1f(at.column, COLUMN)
  gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer())
  gl.enableVertexAttribArray(0)
  gl.vertexAttribPointer(0, 4, gl.FLOAT, false, 0, 0)
  gl.vertexAttribDivisor(0, 1)

  let count = 0
  let states = new Uint8Array(0)
  let sheet = null // the ink of the whole wall, coarser if it is too large for the card

  function drawInk(file) {
    const { cells, width, coarse } = sheet
    for (let row = 0; row * CELLS < file.ink.length; row++) {
      const [x, y] = position(file, HEAD + row * 2)
      const left = Math.round(x / COLUMN) * CELLS
      const line = Math.floor(y / 2 / coarse) * width
      for (let k = 0; k < CELLS; k++) {
        const cell = line + Math.floor((left + k) / coarse)
        cells[cell] = Math.max(cells[cell], file.ink[row * CELLS + k])
      }
    }
  }

  function sendInk() {
    gl.activeTexture(textures[0])
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.R8, sheet.width, sheet.height, 0, gl.RED, gl.UNSIGNED_BYTE, sheet.cells)
    gl.generateMipmap(gl.TEXTURE_2D)
  }

  function place(pieces) {
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array(pieces.flatMap(p => [...p.at, p.n, p.file.number])), gl.STATIC_DRAW)
    count = pieces.length
  }

  return {
    // build draws all files at their places.
    build(files, pieces, world) {
      const most = gl.getParameter(gl.MAX_TEXTURE_SIZE)
      let coarse = 1
      while (world.columns * CELLS / coarse > most || world.height / 2 / coarse > most) coarse *= 2
      const width = Math.ceil(world.columns * CELLS / coarse)
      const height = Math.ceil(world.height / 2 / coarse)
      sheet = { coarse, width, height, cells: new Uint8Array(width * height) }
      place(pieces)
      files.forEach(drawInk)
      sendInk()
      gl.uniform2f(at.world, width * coarse / CELLS * COLUMN, height * coarse * 2)
      const rows = Math.max(1, Math.ceil(files.length / 256))
      states = new Uint8Array(256 * rows * 4)
      const colours = new Uint8Array(256 * rows * 4)
      files.forEach((file, i) => colours.set(rgb(languageColour(file.language)).map(v => v * 255), i * 4))
      gl.activeTexture(textures[2])
      gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, 256, rows, 0, gl.RGBA, gl.UNSIGNED_BYTE, colours)
    },
    // redraw replaces the ink of files that still fit their places.
    redraw(files, pieces) {
      place(pieces)
      for (const file of files) {
        for (let line = HEAD; line < file.room; line += 2) {
          const [x, y] = position(file, line)
          const cell = Math.floor(y / 2 / sheet.coarse) * sheet.width + Math.floor(Math.round(x / COLUMN) * CELLS / sheet.coarse)
          sheet.cells.fill(0, cell, cell + CELLS / sheet.coarse)
        }
        drawInk(file)
      }
      sendInk()
    },
    // setStates asks for [newness, shown, flash, matches] of every file, from 0 to 1.
    setStates(files, stateOf) {
      files.forEach((file, i) => { stateOf(file).forEach((v, k) => { states[i * 4 + k] = v * 255 }) })
      gl.activeTexture(textures[1])
      gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, 256, Math.max(1, states.length / 1024), 0, gl.RGBA, gl.UNSIGNED_BYTE, states.length ? states : new Uint8Array(1024))
    },
    setTheme(theme) {
      gl.uniform3fv(at.age, theme.age.flatMap(rgb))
      gl.uniform3fv(at.paper, rgb(theme.paper))
      gl.uniform3fv(at.accent, rgb(theme.accent))
      gl.uniform1f(at.byLanguage, theme.byLanguage ? 1 : 0)
      gl.clearColor(...rgb(theme.paper), 1)
    },
    draw(camera, width, height, searching, reading) {
      gl.viewport(0, 0, canvas.width, canvas.height)
      gl.clear(gl.COLOR_BUFFER_BIT)
      gl.uniform3f(at.camera, camera.x, camera.y, camera.zoom)
      gl.uniform2f(at.size, width, height)
      gl.uniform1f(at.searching, searching)
      gl.uniform1f(at.reading, reading)
      if (count) gl.drawArraysInstanced(gl.TRIANGLE_STRIP, 0, 4, count)
    },
  }
}
