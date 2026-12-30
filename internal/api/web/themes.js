// A theme colours files by the time since they changed: age holds the colours
// from the oldest to the newest. The others are for text.
export const THEMES = {
  Aurora: {
    paper: '#08070d', raised: '#1d1a2a', line: '#383348', ink: '#f6f0fa', dim: '#958da6', accent: '#5ef2c2',
    age: ['#241f33', '#4b3a86', '#a24cb8', '#ff8da1', '#fff4ea'], keyword: '#d487e8', string: '#ff9fae', number: '#8fb4ff',
  },
  Languages: {
    paper: '#08090a', raised: '#1c1e21', line: '#383b40', ink: '#f4f6f8', dim: '#8d949c', accent: '#ffffff',
    age: ['#24272b', '#4a4f56', '#7d858e', '#b9c1c9', '#ffffff'], byLanguage: true, swatch: ['#35c7e8', '#5a8dff', '#ffd447', '#ff5f4c', '#48dd96'], keyword: '#8fb4ff', string: '#ffc27a', number: '#7de0b0',
  },
  Lagoon: {
    paper: '#050a09', raised: '#14211e', line: '#2a3d39', ink: '#eefaf4', dim: '#7f9a92', accent: '#ff9466',
    age: ['#162421', '#1d5049', '#279482', '#97e6b0', '#fcffe8'], keyword: '#5fd3bd', string: '#c8ee9a', number: '#ffb48f',
  },
  Graphite: {
    paper: '#0a0b0c', raised: '#1e2023', line: '#3a3e43', ink: '#f7f8f9', dim: '#8b929a', accent: '#ff6a3d',
    age: ['#24272b', '#41464d', '#707882', '#b5bdc6', '#ffffff'], keyword: '#ffffff', string: '#aeb8c4', number: '#ff9a7a',
  },
  Print: {
    paper: '#f5f6f7', raised: '#e4e6e9', line: '#c3c7cc', ink: '#0c0d0f', dim: '#6a7078', accent: '#d92b1c',
    age: ['#d5d9dd', '#b0b6bd', '#7b828a', '#3b4046', '#050506'], keyword: '#0c0d0f', string: '#8a4b12', number: '#1c5fa8',
  },
}

const LANGUAGES = {
  Go: '#35c7e8', TypeScript: '#5a8dff', JavaScript: '#ffd447', Python: '#ffb02e', Java: '#ff5f4c', Rust: '#ff8a4c',
  Kotlin: '#b184ff', Swift: '#ff9166', C: '#9db4c0', 'C++': '#7ea6ff', 'C#': '#7ddb6a', Ruby: '#ff4f78', PHP: '#9c94ff',
  Dart: '#3fe0d0', HTML: '#ff7f50', CSS: '#d77bff', SCSS: '#ee82c8', Vue: '#48dd96', Svelte: '#ff6b3d', Shell: '#a5e055',
  SQL: '#ff9bd2', Lua: '#8791ff', Markdown: '#cfd4d8', JSON: '#a8a08a', YAML: '#ff93a8', TOML: '#c79a78', XML: '#a99ccc',
}
export const languageColour = language => LANGUAGES[language] || '#8b9299'
export const rgb = hex => [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16) / 255)
