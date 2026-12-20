// Compile an explicitly selected declaration environment. Only declarations,
// package metadata and the compiler's ES library participate.
import { createRequire } from "node:module";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

const require = createRequire(new URL("../../tests/corpus/typescript/package.json", import.meta.url));
const ts = require("typescript");

export function declarations(entries) {
  const options = {
    types: [], strict: true, lib: ["lib.es2023.d.ts"], target: ts.ScriptTarget.ES2023,
    module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler,
    skipLibCheck: true, noEmit: true,
  };
  const files = new Map();
  const names = new Set();
  for (const entry of entries) {
    const split = entry.indexOf("=");
    const name = split < 0 ? "" : entry.slice(0, split);
    const path = resolve(entry.slice(split + 1));
    if (!/\.d\.[cm]?ts$/.test(path) || !ts.sys.fileExists(path)) throw new Error("Expected a declaration file: " + path);
    if ((name && names.has(name)) || files.has(path)) throw new Error("Duplicate entry " + entry);
    files.set(path, name);
    names.add(name);
  }
  if (!files.size) throw new Error("Usage: node declarations.mjs [package=]path.d.ts ...");
  const host = ts.createCompilerHost(options);
  const allowed = p => /(?:\.d\.[cm]?ts|package\.json)$/.test(p);
  host.fileExists = p => allowed(p) && ts.sys.fileExists(p);
  host.readFile = p => allowed(p) ? ts.sys.readFile(p) : undefined;
  const program = ts.createProgram([...files.keys()], options, host);
  const error = program.getSyntacticDiagnostics()[0];
  if (error) throw new Error(ts.flattenDiagnosticMessageText(error.messageText, "\n"));
  const checker = program.getTypeChecker();
  const types = Object.create(null);
  const ids = new Map();
  const pending = [];
  const external = s => s.declarations?.length && s.declarations.every(d => !program.isSourceFileDefaultLibrary(d.getSourceFile()));

  // Model identity follows the instantiated checker type. A breadth-first
  // worklist shares cycles and bounds expansion of recursive generics.
  function ref(t, depth = 0, container = true) {
    if (t.flags & ts.TypeFlags.StringLike) return "string";
    if (t.flags & ts.TypeFlags.NumberLike) return "number";
    if (t.flags & ts.TypeFlags.BooleanLike) return "boolean";
    if (t.isThisType) t = t.getConstraint();
    if (!t || !(t.flags & ts.TypeFlags.Object)) return "?";
    if (ids.has(t)) return ids.get(t);
    if (depth > 2) return "?";
    if (container && checker.isArrayType(t)) {
      const element = checker.getTypeArguments(t)[0];
      return element ? ref(element, depth + 1, false) + "[]" : "?";
    }
    if (container && t.symbol?.name === "Promise" && !external(t.symbol)) {
      const value = checker.getTypeArguments(t)[0];
      return value ? "Promise<" + ref(value, depth + 1, false) + ">" : "?";
    }
    if (!t.symbol || !external(t.symbol) || t.getProperties().length === 0) return "?";
    const id = "t" + ids.size;
    ids.set(t, id);
    pending.push({ id, t, depth });
    return id;
  }

  function result(signatures, depth) {
    if (!signatures.length) return "";
    const results = new Set(signatures.map(s => ref(s.getReturnType(), depth)));
    return results.size === 1 ? [...results][0] : "?";
  }

  // The checker substitutes the declaring class for a polymorphic this.
  // Keep the original result syntax so subclasses retain their own members.
  function callable(signatures, depth, method = false) {
    const alternatives = signatures.map(s => {
      const decl = s.getDeclaration();
      const params = s.getParameters();
      const rest = decl?.parameters?.some(p => p.dotDotDotToken);
      const type = s.getReturnType();
      const result = method && decl?.type && ts.isThisTypeNode(decl.type) ? "this" : ref(type, depth);
      const alt = { min: s.minArgumentCount, max: rest ? -1 : params.length, result };
      const slot = s.typeParameters?.indexOf(type) ?? -1;
      if (slot >= 0) {
        alt.typeParameter = slot + 1;
        if (params.length === 1 && !rest && checker.getTypeOfSymbolAtLocation(params[0], decl) === type) {
          alt.identity = true;
        }
      }
      return alt;
    });
    const common = alternatives[0].result;
    if (alternatives.every(a => a.result === common && !a.typeParameter)) return { common };
    return { common: "?", alternatives };
  }

  function binding(symbol) {
    const s = symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
    const out = {};
    if (!external(s)) return out;
    if (s.flags & ts.SymbolFlags.Type) out.type = ref(checker.getDeclaredTypeOfSymbol(s));
    if (s.flags & ts.SymbolFlags.Namespace) out.namespace = true;
    if (s.flags & ts.SymbolFlags.Value && !checker.getTypeOnlyAliasDeclaration(symbol)) {
      const value = checker.getTypeOfSymbolAtLocation(s, s.valueDeclaration ?? s.declarations[0]);
      out.value = ref(value);
      out.construct = result(value.getConstructSignatures(), 0);
      const calls = value.getCallSignatures();
      if (calls.length) {
        const { common, alternatives } = callable(calls, 0);
        out.call = common;
        if (alternatives) out.overloads = alternatives;
      }
    }
    return out;
  }

  const exportsOf = s => Object.fromEntries(checker.getExportsOfModule(s).map(x => [x.name, binding(x)]));
  const modules = Object.create(null);
  for (const [path, name] of files) {
    if (!name) continue;
    const s = checker.getSymbolAtLocation(program.getSourceFile(path));
    if (!s) throw new Error("Expected a module declaration: " + path);
    modules[name] = exportsOf(s);
  }
  for (const s of checker.getAmbientModules()) {
    const name = s.name.slice(1, -1);
    if (!external(s) || name.includes("*") || modules[name]) continue;
    modules[name] = exportsOf(s);
  }
  const globals = Object.create(null);
  const lib = program.getSourceFiles().find(f => program.isSourceFileDefaultLibrary(f));
  if (!lib) throw new Error("Expected the ES2023 default library");
  for (const s of checker.getSymbolsInScope(lib, ts.SymbolFlags.Value | ts.SymbolFlags.Type | ts.SymbolFlags.Namespace)) {
    if (external(s)) globals[s.name] = binding(s);
  }
  for (const { id, t, depth } of pending) {
    const methods = Object.create(null), properties = Object.create(null), overloads = Object.create(null);
    for (const member of t.getProperties()) {
      if (!member.declarations?.length || member.flags & ts.SymbolFlags.Optional || member.name.startsWith("__@") || member.name.startsWith("#")) continue;
      if (member.declarations.some(d => ts.getCombinedModifierFlags(d) & ts.ModifierFlags.NonPublicAccessibilityModifier)) continue;
      const value = checker.getTypeOfSymbolAtLocation(member, member.declarations[0]);
      const calls = value.getCallSignatures();
      if (calls.length) {
        const { common, alternatives } = callable(calls, depth + 1, true);
        methods[member.name] = common;
        if (alternatives) overloads[member.name] = alternatives;
      } else properties[member.name] = ref(value, depth + 1);
    }
    types[id] = { methods, properties };
    if (Object.keys(overloads).length) types[id].overloads = overloads;
  }
  return { globals, modules, types };
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  process.stdout.write(JSON.stringify(declarations(process.argv.slice(2))) + "\n");
}
