import { CELLS, COLUMN, GUTTER, HEAD, WIDTH } from './layout.js'
import { languageColour, rgb } from './themes.js'

// The graphics card draws the wall: one rectangle for each file, filled with its
// ink in the colour of its age.

const ROWS = 4096 // rows of ink in a column of the sheet, each two lines high
const float = n => n.toFixed(3)

const VERTEX = `#version 300 es
precision highp float; precision highp int;
layout(location = 0) in vec4 from;   // x, y, width, height
layout(location = 1) in vec4 to;
layout(location = 2) in vec4 inner;  // first row of ink, lines, lines in a column, width in lines
uniform vec3 camera; uniform vec2 size; uniform float moved;
uniform sampler2D states, languages;
out vec2 at, edge; flat out vec2 pixels; flat out vec4 state, ink; flat out vec3 language;
void main() {
  vec2 corner = vec2(gl_VertexID & 1, gl_VertexID >> 1);
  vec4 box = mix(from, to, moved);
  int i = gl_InstanceID;
  state = texelFetch(states, ivec2(i % 256, i / 256), 0);
  language = texelFetch(languages, ivec2(i % 256, i / 256), 0).rgb;
  ink = inner;
  edge = corner;
  pixels = box.zw * camera.z;
  at = corner * inner.w * vec2(1., box.w / max(box.z, 1e-6));
  vec2 c = (box.xy + corner * box.zw - camera.xy) * camera.z / size * 2.;
  gl_Position = vec4(c.x, -c.y, 0., 1.);
}`

const FRAGMENT = `#version 300 es
precision highp float;
in vec2 at, edge; flat in vec2 pixels; flat in vec4 state, ink; flat in vec3 language; // newness, shown, flash, lit
uniform sampler2D sheet; uniform vec3 age[5]; uniform vec3 paper, accent;
uniform float dimmed, byLanguage, columns;
out vec4 colour;
vec3 aged(float t) {
  t = clamp(t, 0., .9999) * 4.; int i = int(t);
  return mix(age[i], age[i + 1], fract(t));
}
float inkAt() {
  float row = at.y - ${float(HEAD)};
  float column = floor(at.x / ${float(COLUMN)});
  float across = (at.x - column * ${float(COLUMN)} - ${float(GUTTER)}) / ${float(WIDTH)};
  float line = column * ink.z + row;
  vec2 dx = dFdx(at), dy = dFdy(at), unit = vec2(1. / ${float(WIDTH)} / columns, .5 / ${float(ROWS)});
  if (row < 0. || row >= ink.z || line >= ink.y || across < 0. || across > 1.) return 0.;
  float place = ink.x + line * .5;
  float strip = floor(place / ${float(ROWS)});
  return textureGrad(sheet, vec2((strip + across) / columns, place / ${float(ROWS)} - strip), dx * unit, dy * unit).r;
}
void main() {
  if (state.g < .5) discard;
  float fresh = state.r;
  vec3 hue = aged(fresh);
  if (byLanguage > .5) hue = mix(paper, language, .22 + .78 * smoothstep(0., .6, fresh));
  float dark = 1. - exp(-inkAt() * 5.2);
  float reading = clamp((pixels.x / ink.w - 5.) / 4., 0., 1.);
  float cover = .2 + .2 * fresh + dark * (.8 - .2 * fresh);
  cover *= mix(1., state.a > .5 ? 1. : .2, dimmed) * (1. - reading * .96);
  vec3 c = mix(paper, hue, clamp(cover, 0., 1.));
  c = mix(c, accent, state.b * (.3 + .7 * dark) * (1. - reading * .8));
  // A thin line of paper separates neighbours, thinner around small tiles.
  vec2 away = min(edge, 1. - edge) * pixels;
  float line = min(1., .11 * min(pixels.x, pixels.y));
  colour = vec4(mix(paper, c, clamp(min(away.x, away.y) / max(line, .01), 0., 1.)), 1.);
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
  const at = Object.fromEntries(['camera', 'size', 'moved', 'age', 'paper', 'accent', 'dimmed', 'byLanguage', 'columns'].map(n => [n, uniform(n)]))
  const textures = ['sheet', 'states', 'languages'].map((name, unit) => {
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
  if (sharp) gl.texParameterf(gl.TEXTURE_2D, sharp.TEXTURE_MAX_ANISOTROPY_EXT, 8)
  gl.pixelStorei(gl.UNPACK_ALIGNMENT, 1)
  const buffers = [0, 1, 2].map(location => {
    const buffer = gl.createBuffer()
    gl.bindBuffer(gl.ARRAY_BUFFER, buffer)
    gl.enableVertexAttribArray(location)
    gl.vertexAttribPointer(location, 4, gl.FLOAT, false, 0, 0)
    gl.vertexAttribDivisor(location, 1)
    return buffer
  })
  const send = (location, data) => {
    gl.bindBuffer(gl.ARRAY_BUFFER, buffers[location])
    gl.bufferData(gl.ARRAY_BUFFER, data, gl.DYNAMIC_DRAW)
  }

  let count = 0
  let states = new Uint8Array(0)
  let cells = new Uint8Array(0) // the ink of all files, one column of the sheet beside the other
  let strips = 1

  function drawInk(file) {
    for (let row = 0; row * CELLS < file.ink.length; row++) {
      const place = file.start + row
      cells.set(file.ink.subarray(row * CELLS, (row + 1) * CELLS), ((place % ROWS) * strips + Math.floor(place / ROWS)) * CELLS)
    }
  }
  function sendInk() {
    gl.activeTexture(textures[0])
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.R8, strips * CELLS, ROWS, 0, gl.RED, gl.UNSIGNED_BYTE, cells)
    gl.generateMipmap(gl.TEXTURE_2D)
  }
  const sendInner = files => send(2, new Float32Array(files.flatMap(f => [f.start, f.lines, f.rows, f.w / f.scale])))

  return {
    // build takes all files. Each gets some room in the sheet of ink, so that
    // small edits move nothing.
    build(files) {
      let rows = 0
      for (const file of files) {
        file.start = rows
        file.room = Math.ceil(file.lines * 1.05) + 8
        rows += Math.ceil(file.room / 2)
      }
      // shortcut: code beyond what fits the card's largest texture (about 33
      // million lines) stays blank, split the sheet if anyone gets there.
      strips = Math.min(Math.floor(gl.getParameter(gl.MAX_TEXTURE_SIZE) / CELLS), Math.max(1, Math.ceil(rows / ROWS)))
      cells = new Uint8Array(strips * ROWS * CELLS)
      files.forEach(file => { if (file.start + file.room / 2 < strips * ROWS) drawInk(file) })
      sendInk()
      sendInner(files)
      gl.uniform1f(at.columns, strips)
      count = files.length
      const height = Math.max(1, Math.ceil(count / 256))
      states = new Uint8Array(256 * height * 4)
      const colours = new Uint8Array(256 * height * 4)
      files.forEach((file, i) => colours.set(rgb(languageColour(file.language)).map(v => v * 255), i * 4))
      gl.activeTexture(textures[2])
      gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, 256, height, 0, gl.RGBA, gl.UNSIGNED_BYTE, colours)
    },
    // redraw replaces the ink of files that still fit their room.
    redraw(files, changed) {
      for (const file of changed) {
        const { ink } = file
        file.ink = new Uint8Array(Math.ceil(file.room / 2) * CELLS)
        file.ink.set(ink)
        drawInk(file)
        file.ink = ink
      }
      sendInk()
      sendInner(files)
    },
    // move sends all files to new places. They start where startOf says.
    move(files, placeOf, startOf) {
      const places = new Float32Array(files.flatMap(placeOf))
      send(0, startOf ? new Float32Array(files.flatMap(startOf)) : places)
      send(1, places)
    },
    // setStates asks for [newness, shown, flash, lit] of every file, from 0 to 1.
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
    draw(camera, width, height, moved, dimmed) {
      gl.viewport(0, 0, canvas.width, canvas.height)
      gl.clear(gl.COLOR_BUFFER_BIT)
      gl.uniform3f(at.camera, camera.x, camera.y, camera.zoom)
      gl.uniform2f(at.size, width, height)
      gl.uniform1f(at.moved, moved)
      gl.uniform1f(at.dimmed, dimmed)
      if (count) gl.drawArraysInstanced(gl.TRIANGLE_STRIP, 0, 4, count)
    },
  }
}
