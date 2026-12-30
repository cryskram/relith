import com.sun.source.tree.*; import com.sun.source.util.*; import javax.lang.model.element.*; import javax.tools.*; import java.nio.file.*; import java.util.*; import java.util.stream.*;
/** Which file each call really goes to, from javac's attribution. Missing dependencies leave some calls unresolved. */
public class Truth { public static void main(String[] a) throws Exception {
  Path root = Paths.get(a[0]).toRealPath(); List<Path> files = new ArrayList<>();
  for (int i = 1; i < a.length; i++) try (Stream<Path> s = Files.walk(root.resolve(a[i]))) { s.filter(p -> p.toString().endsWith(".java") && !p.endsWith("module-info.java") && !p.endsWith("package-info.java")).forEach(files::add); }
  JavaCompiler c = ToolProvider.getSystemJavaCompiler(); var fm = c.getStandardFileManager(d -> {}, null, null);
  JavacTask t = (JavacTask) c.getTask(null, fm, d -> {}, List.of("-proc:none", "-XDshould-stop.ifError=FLOW", "-Xmaxerrs", "1"), null, fm.getJavaFileObjectsFromPaths(files));
  List<CompilationUnitTree> units = new ArrayList<>(); t.parse().forEach(units::add); try { t.analyze(); } catch (Throwable e) { System.err.println(e); }
  Trees trees = Trees.instance(t); Map<Element, String> home = new HashMap<>(); StringBuilder out = new StringBuilder(); int[] n = new int[2];
  for (var u : units) { String from = root.relativize(Paths.get(u.getSourceFile().toUri())).toString(); out.append(from).append("\t\n");
    new TreePathScanner<Void, Void>() {
      void call(Element e) { n[0]++; if (e == null) { n[1]++; return; } TreePath p = trees.getPath(e); if (p == null) return; String to = root.relativize(Paths.get(p.getCompilationUnit().getSourceFile().toUri())).toString(); if (!to.equals(from)) out.append(from).append('\t').append(to).append('\n'); }
      public Void visitMethodInvocation(MethodInvocationTree m, Void v) { call(trees.getElement(new TreePath(getCurrentPath(), m.getMethodSelect()))); return super.visitMethodInvocation(m, v); }
      public Void visitNewClass(NewClassTree m, Void v) { Element e = trees.getElement(getCurrentPath()); call(e == null ? null : e.getEnclosingElement()); return super.visitNewClass(m, v); }
    }.scan(u, null); }
  System.err.println(files.size() + " files, calls " + n[0] + ", unresolved " + n[1]); System.out.print(out); } }
