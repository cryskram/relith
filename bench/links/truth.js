// Which file each call really goes to, from the TypeScript type checker.
// usage: node truth.js TYPESCRIPT_JS ROOT [DIR_OF_TSCONFIG]
const [tsPath, root] = process.argv.slice(2), ts = require(tsPath), path = require("path"), fs = require("fs");
const files = []; (function walk(d) { for (const e of fs.readdirSync(d, { withFileTypes: true })) { const p = path.join(d, e.name);
  if (e.isDirectory()) { if (!/^(node_modules|\.git|dist|out|build)$/.test(e.name)) walk(p); } else if (/\.tsx?$/.test(e.name) && !/\.d\.ts$/.test(e.name)) files.push(p); } })(root);
const cfg = ts.readConfigFile(path.join(process.argv[4] || root, "tsconfig.json"), ts.sys.readFile).config || {};
const o = ts.convertCompilerOptionsFromJson(cfg.compilerOptions || {}, process.argv[4] || root).options;
const program = ts.createProgram(files, { ...o, noEmit: true, skipLibCheck: true, types: [], allowJs: false, composite: false, incremental: false, noLib: false });
const checker = program.getTypeChecker(), known = new Set(files), rel = f => path.relative(root, f);
for (const f of files) { const sf = program.getSourceFile(f); if (!sf) continue; const to = new Set(); 
  (function visit(n) {
    if (n.kind === ts.SyntaxKind.CallExpression || n.kind === ts.SyntaxKind.NewExpression) { let c = n.expression; if (c.name && c.kind === ts.SyntaxKind.PropertyAccessExpression) c = c.name;
      let s = c && checker.getSymbolAtLocation(c); if (s && s.flags & ts.SymbolFlags.Alias) s = checker.getAliasedSymbol(s);
      for (const d of (s && s.declarations) || []) { const g = d.getSourceFile().fileName; if (known.has(g) && g !== f) to.add(rel(g)); } }
    ts.forEachChild(n, visit); })(sf);
  console.log(rel(f) + "\t"); for (const g of to) if (g !== rel(f)) console.log(rel(f) + "\t" + g); }
