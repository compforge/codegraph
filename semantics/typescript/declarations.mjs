// Project sources select module names. Only declarations, package metadata
// and the compiler's ES library participate in the declaration program.
import { createRequire } from "node:module";
import { realpathSync } from "node:fs";
import { basename, dirname, isAbsolute, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";

const require = createRequire(new URL("../../tests/verifier/oracle/typescript/package.json", import.meta.url));
const ts = require("typescript");
const declarationFile = /\.d\.[cm]?ts$/;

// +spec=Compare only the external member model. Keep checker identities for
// declarations, and share a result only within an overlapping overload set.
// +link=component://docs/frontend/typescript.md#声明环境
function shareOverloadResults(types, groups) {
  if (!groups.length) return;

  // Start with all references alike, then split classes by the previous
  // round's member targets. Recursive models need no recursive traversal.
  const models = Object.entries(types).map(([id, model]) => ({
    id, model, properties: Object.keys(model.properties).sort(),
    optional: Object.keys(model.optionalProperties ?? {}).sort(), methods: Object.keys(model.methods).sort(),
  }));
  let classes = new Map();
  const resultKey = ref => ref.replace(/\bt\d+\b/g, id => classes.get(id) ?? "*");
  // Long chains of exported types can exceed the generator's expansion
  // depth. Never use a partial partition as proof of equivalence.
  for (let round = 0; round < 32; round++) {
    const next = new Map(), representatives = new Map();
    const inputs = params => params?.map(p => [resultKey(p.type), p.nullable, p.receiverArgument]);
    for (const { id, model, properties, optional, methods } of models) {
      const key = JSON.stringify([
        classes.get(id),
        model.variants?.map(resultKey),
        model.receiverResults && Object.keys(model.receiverResults).sort().map(name => [name, model.receiverResults[name]]),
        properties.map(name => [name, resultKey(model.properties[name]), model.literals?.[name]]),
        optional.map(name => [name, resultKey(model.optionalProperties[name]), inputs(model.parameters?.[name])]),
        methods.map(name => [name, resultKey(model.methods[name]),
          inputs(model.parameters?.[name]),
          model.overloads?.[name]?.map(s => [s.min, s.max, s.typeParameter, s.identity, s.options, resultKey(s.result)])]),
      ]);
      if (!representatives.has(key)) representatives.set(key, id);
      next.set(id, representatives.get(key));
    }
    const stable = models.every(({ id }) => classes.get(id) === next.get(id));
    classes = next;
    if (!stable) continue;

    for (const group of groups) shareOverlappingResults(group, resultKey);
    return;
  }
}

// Sweep arity intervals without reordering the published signatures.
function shareOverlappingResults(group, resultKey) {
  const ranges = new Map();
  for (const sig of group.slice().sort((a, b) => a.min - b.min)) {
    if (sig.typeParameter) continue;
    const key = resultKey(sig.result);
    const range = ranges.get(key);
    const max = sig.max < 0 ? Infinity : sig.max;
    if (!range || sig.min > range.max) {
      ranges.set(key, { result: sig.result, max });
    } else {
      sig.result = range.result;
      range.max = Math.max(range.max, max);
    }
  }
}

// +spec=Only the requested public specifier selects a declaration. Use the
// compiler's import conditions and reject fallbacks into another package.
// +link=component://docs/frontend/typescript.md#声明环境
function packageEntry(specifier, manifest, options, host) {
  if (!host.fileExists(manifest)) throw new Error("Missing package manifest " + manifest);
  const { name, exports } = JSON.parse(host.readFile(manifest));
  if (typeof name !== "string" || !name || (specifier !== name && !specifier.startsWith(name + "/")) ||
      specifier.split("/").some(part => !part || part === "." || part === ".." || part.includes("\\"))) {
    throw new Error("Invalid package entry " + specifier + " for " + manifest);
  }
  // A package with exports resolves its own name. Legacy packages use the
  // directory entry (types, typings or index) or a relative subpath.
  const subpath = specifier === name ? "./" : "." + specifier.slice(name.length);
  const request = exports === undefined ? subpath : specifier;
  const root = dirname(manifest);
  const realRoot = ts.sys.realpath(root);
  const within = (base, path) => {
    const parts = relative(base, path).split(sep);
    return parts[0] !== ".." && !parts.includes("node_modules");
  };
  const inside = path => within(root, path) && within(realRoot, ts.sys.realpath(path));
  const local = {
    fileExists: p => inside(p) && host.fileExists(p),
    readFile: p => inside(p) ? host.readFile(p) : undefined,
    directoryExists: p => inside(p) && host.directoryExists(p),
  };
  const result = ts.resolveModuleName(request, manifest, options, local).resolvedModule;
  if (!result) throw new Error("No declaration for " + specifier + " in " + manifest);
  return result.resolvedFileName;
}

// +spec=At the minimum arity, a later optional tail cannot change the
// result if the earlier overload saw exactly the same parameter types.
// Merged declarations and specialized signatures can reorder candidates.
// +link=component://docs/frontend/typescript.md#声明环境
function refineInputs(checker, signatures, alternatives) {
  const inputs = signatures.map((s, i) => {
    const decl = s.getDeclaration();
    if (!decl || s.typeParameters?.length || s.thisParameter || alternatives[i].max < 0) return;
    return s.getParameters().map(p => checker.getTypeOfSymbolAtLocation(p, decl));
  });
  for (const [i, params] of inputs.entries()) {
    if (!params) continue;
    const sig = signatures[i], alt = alternatives[i];
    if (alt.min < alt.max && !(sig.flags & ts.SignatureFlags.HasLiteralTypes)) {
      const prefix = params.slice(0, alt.min);
      if (inputs.some((prev, j) => j < i && prev && signatures[j].minArgumentCount <= alt.min &&
          signatures[j].getDeclaration().parent === sig.getDeclaration().parent &&
          prefix.every((p, slot) => prev[slot] === p))) {
        alt.min++;
      }
    }
    const options = params.flatMap((type, argument) => optionLiterals(checker, type, argument));
    if (options.length) alt.options = options;
  }
}

// A direct object literal cannot match a primitive alternative. Every
// remaining shape must agree on the field before it can exclude a signature.
function optionLiterals(checker, type, argument) {
  const flags = ts.TypeFlags;
  const primitive = flags.StringLike | flags.NumberLike | flags.BooleanLike | flags.BigIntLike |
    flags.ESSymbolLike | flags.Null | flags.Undefined;
  const shapes = (type.isUnion() ? type.types : [type]).filter(t => !(t.flags & primitive));
  if (!shapes.length || shapes.some(t => !(t.flags & (flags.Object | flags.Intersection)))) return [];
  const options = [];
  for (const field of shapes[0].getProperties()) {
    if (!field.name || !(field.flags & ts.SymbolFlags.Property) || field.name.startsWith("__@")) continue;
    let kind, value, required = true;
    for (const shape of shapes) {
      const member = shape.getProperty(field.name);
      if (!member?.declarations?.length) { kind = undefined; break; }
      const t = checker.getNonNullableType(checker.getTypeOfSymbolAtLocation(member, member.declarations[0]));
      const next = t.isStringLiteral() ? t.value : t.flags & flags.BooleanLiteral ? t.intrinsicName === "true" : undefined;
      if (next === undefined || (kind && next !== value)) { kind = undefined; break; }
      kind = typeof next;
      value = next;
      required &&= !(member.flags & ts.SymbolFlags.Optional);
    }
    if (kind) options.push({ argument, property: field.name, kind, value: String(value), required });
  }
  return options.sort((a, b) => a.property < b.property ? -1 : a.property > b.property ? 1 : 0);
}

function diagnosticError(file, diagnostic) {
  const message = ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n");
  throw new Error(file + ": TS" + diagnostic.code + ": " + message);
}

// +spec=The project's root files are the entire search space. Reading
// literal module names must not resolve imports or execute source code.
// +link=component://docs/frontend/typescript.md#声明环境
function projectImports(projects, selected, environment) {
  const files = new Set();
  for (const project of new Set(projects.map(path => resolve(path)))) {
    const config = ts.getParsedCommandLineOfConfigFile(project, {}, {
      ...ts.sys, onUnRecoverableConfigFileDiagnostic: d => diagnosticError(project, d),
    });
    if (config.errors.length) diagnosticError(project, config.errors[0]);
    environment?.configure(config.options);
    for (const file of config.fileNames) {
      if (!declarationFile.test(file) && /\.(?:[jt]sx?|[cm][jt]s)$/.test(file)) files.add(file);
    }
  }
  const imports = new Set();
  const options = { allowJs: true, noResolve: true, noLib: true, types: [] };
  const host = ts.createCompilerHost(options);
  // noResolve prevents adding dependencies to the program but still probes
  // the filesystem. Intercept the compiler's literals, including JS JSDoc.
  host.resolveModuleNameLiterals = (literals, file, _reference, opts, source) => {
    for (const literal of literals) {
      if (source.isDeclarationFile || !isImportUsage(literal.parent) || !selected(packageName(literal.text))) continue;
      if (literal.text.includes("*")) {
        throw new Error("Unsupported wildcard package entry " + literal.text + " in " + file);
      }
      if (ts.getModeForUsageLocation(source, literal, opts) === ts.ModuleKind.CommonJS) {
        throw new Error("Unsupported require resolution mode for " + literal.text + " in " + file);
      }
      imports.add(literal.text);
    }
    return literals.map(() => ({ resolvedModule: undefined }));
  };
  const program = ts.createProgram([...files], options, host);
  for (const file of files) {
    const source = program.getSourceFile(file);
    if (!source) throw new Error("Cannot read project source " + file);
    const error = program.getSyntacticDiagnostics(source)[0];
    if (error) diagnosticError(file, error);
  }
  return [...imports].sort();
}

function isImportUsage(node) {
  return ts.isImportDeclaration(node) || ts.isExportDeclaration(node) || ts.isJSDocImportTag(node) ||
    (ts.isLiteralTypeNode(node) && ts.isImportTypeNode(node.parent)) ||
    (ts.isCallExpression(node) && node.expression.kind === ts.SyntaxKind.ImportKeyword);
}

function packageName(specifier) {
  return specifier.split("/", specifier.startsWith("@") ? 2 : 1).join("/");
}

const packagePattern = /^(?:@[\w~-][\w.~-]*\/)?[\w~-][\w.~-]*$/;

// +spec=Only a direct package name may select a manifest under the supplied
// root. Subpaths belong to packageEntry, never to filesystem discovery.
// +link=component://docs/frontend/typescript.md#声明环境
function installedManifest(root, name) {
  if (!packagePattern.test(name)) return;
  const dir = resolve(root.path, name);
  if (!ts.sys.directoryExists(dir)) return;
  const realDir = realpathSync(dir);
  const path = relative(root.real, realDir);
  if (!path || path.split(sep)[0] === ".." || isAbsolute(path)) {
    throw new Error("Package escapes --node-modules: " + dir);
  }
  const manifest = resolve(dir, "package.json");
  if (!ts.sys.fileExists(manifest)) return;
  if (realpathSync(manifest) !== resolve(realDir, "package.json")) {
    throw new Error("Package redirects its manifest: " + manifest);
  }
  return manifest;
}

function declarationInputs(entries, { project = [], package: manifests = [], "node-modules": roots = [] }, environment) {
  const inputs = entries.map(entry => {
    const split = entry.indexOf("=");
    return [split < 0 ? "" : entry.slice(0, split), resolve(entry.slice(split + 1))];
  });
  if (!project.length && !manifests.length && !roots.length) return inputs;
  if (!project.length || (!manifests.length && !roots.length)) {
    throw new Error("Use --project with --package or --node-modules");
  }
  if (roots.length > 1) throw new Error("Supply --node-modules only once");
  if (roots.length && (!roots[0] || !ts.sys.directoryExists(roots[0]))) {
    throw new Error("Expected a directory for --node-modules: " + roots[0]);
  }
  const root = roots.length ? { path: resolve(roots[0]), real: realpathSync(roots[0]) } : undefined;
  const packages = new Map();
  function register(manifest, requested) {
    if (basename(manifest) !== "package.json" || !ts.sys.fileExists(manifest)) {
      throw new Error("Expected a package manifest " + manifest);
    }
    const { name } = JSON.parse(ts.sys.readFile(manifest));
    if (typeof name !== "string" || !packagePattern.test(name) || (requested && requested !== name)) {
      throw new Error("Invalid package name in " + manifest);
    }
    if (packages.has(name) && packages.get(name) !== manifest) {
      throw new Error("Conflicting manifests for " + name + ": " + packages.get(name) + " and " + manifest);
    }
    packages.set(name, manifest);
  }
  for (const manifest of new Set(manifests.map(path => resolve(path)))) register(manifest);
  const checked = new Set();
  const imports = projectImports(project, name => {
    if (root && !checked.has(name)) {
      checked.add(name);
      const manifest = installedManifest(root, name);
      if (manifest) register(manifest, name);
    }
    return packages.has(name);
  }, environment);
  for (const path of environment?.ambient() ?? []) {
    if (!inputs.some(([name, file]) => !name && file === path)) inputs.push(["", path]);
  }
  // Positional manifests constrain the version without opting their
  // packages into automatic discovery.
  const owners = new Map(packages);
  const explicit = new Map(inputs);
  for (const [specifier, path] of inputs) {
    const name = packageName(specifier);
    if (!packages.has(name) && basename(path) !== "package.json") continue;
    const manifest = owners.get(name);
    if (manifest && manifest !== path) throw new Error("Conflicting declaration for " + specifier + " and " + manifest);
    owners.set(name, path);
  }
  for (const specifier of imports) {
    if (!explicit.has(specifier)) inputs.push([specifier, packages.get(packageName(specifier))]);
  }
  if (!inputs.length) throw new Error("No project imports matched the supplied package manifests");
  return inputs;
}

export function declarations(entries, selection = {}) {
  return compileDeclarations(entries, selection).summary;
}

// +spec=The checker receives only the declarations and package metadata
// read by this compilation under the explicit installation directory.
// +link=component://docs/frontend/typescript.md#声明环境
function checkerProject(host, options, selection) {
  const roots = selection["node-modules"];
  if (roots?.length !== 1) throw new Error("--environment requires one --node-modules directory");
  const root = resolve(roots[0]);
  const real = realpathSync(root);
  options.typeRoots = [resolve(root, "@types")];
  const library = dirname(ts.getDefaultLibFilePath(options));
  const project = { files: Object.create(null), roots: [], paths: Object.create(null) };
  const inside = (base, path) => {
    const part = relative(base, path);
    return part && part.split(sep)[0] !== ".." && !isAbsolute(part);
  };
  // TypeScript may canonicalize an entry before passing it back to the
  // host. Keep virtual names relative to the spelling used for that read.
  const base = path => inside(root, path) ? root : inside(real, path) ? real : undefined;
  function key(path) {
    const dir = base(path);
    if (!dir || !inside(real, realpathSync(path))) {
      throw new Error("Declaration outside --node-modules: " + path);
    }
    const name = relative(dir, path).split(sep).join("/");
    if (name.includes("\\")) throw new Error("Invalid virtual file name " + name);
    return name;
  }
  const isLibrary = path => dirname(path) === library && /^lib\..*\.d\.ts$/.test(basename(path));
  const exists = host.fileExists;
  host.fileExists = path => {
    if (isLibrary(path)) return exists(path);
    if (!base(path) || !exists(path)) return false;
    key(path);
    return true;
  };
  host.readFile = path => {
    if (!host.fileExists(path)) return undefined;
    if (isLibrary(path)) return ts.sys.readFile(path);
    const name = key(path);
    return project.files[name] ??= ts.sys.readFile(path);
  };
  let types;
  const ambientRoots = new Set();
  return {
    // +why=The two compilers may choose different typesVersions entries.
    // Follow only type directives reachable from selected ambient roots.
    // Iteration over the set includes newly discovered roots and stops on cycles.
    finish(program) {
      const reachable = new Set();
      for (const path of ambientRoots) {
        const source = program.getSourceFile(path);
        if (!source) throw new Error("Missing ambient declaration " + path);
        reachable.add(source);
      }
      for (const source of reachable) {
        for (const ref of source.referencedFiles) {
          const file = program.getSourceFileFromReference(source, ref);
          if (file) reachable.add(file);
        }
        program.forEachResolvedModule(({ resolvedModule }) => {
          const file = resolvedModule && program.getSourceFile(resolvedModule.resolvedFileName);
          if (file) reachable.add(file);
        }, source);
        program.forEachResolvedTypeReferenceDirective(({ resolvedTypeReferenceDirective: ref }) => {
          const file = ref && program.getSourceFile(ref.resolvedFileName);
          if (!file) return;
          reachable.add(file);
          ambientRoots.add(file.fileName);
        }, source);
      }
      project.roots = [...ambientRoots].map(key);
      return project;
    },
    // One shared environment must not expose one project's globals to
    // another. Only common, explicitly named ambient packages are eligible.
    configure(config) {
      const requested = new Set(config.typeRoots ? [] : config.types ?? []);
      types = types ? new Set([...types].filter(name => requested.has(name))) : requested;
    },
    *ambient() {
      for (const name of types ?? []) {
        if (!packagePattern.test(name)) continue;
        const { resolvedTypeReferenceDirective: decl } = ts.resolveTypeReferenceDirective(name, undefined, options, host);
        if (decl?.resolvedFileName) yield decl.resolvedFileName;
      }
    },
    entry(name, path) {
      const file = key(path);
      if (!name) ambientRoots.add(path);
      else project.paths[name] = ["/node_modules/" + file];
    },
  };
}

const typesPerDeclaration = 256;

function compileDeclarations(entries, selection) {
  const options = {
    types: [], strict: true, lib: ["lib.es2023.d.ts"], target: ts.ScriptTarget.ES2023,
    module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler,
    skipLibCheck: true, noEmit: true,
  };
  const host = ts.createCompilerHost(options);
  const allowed = p => declarationFile.test(p) || basename(p) === "package.json";
  host.fileExists = p => allowed(p) && ts.sys.fileExists(p);
  host.readFile = p => allowed(p) ? ts.sys.readFile(p) : undefined;
  const environment = selection.environment ? checkerProject(host, options, selection) : undefined;
  const files = new Set();
  const named = new Map();
  for (const [name, input] of declarationInputs(entries, selection, environment)) {
    const path = name && basename(input) === "package.json" ? packageEntry(name, input, options, host) : input;
    if (!declarationFile.test(path) || !ts.sys.fileExists(path)) throw new Error("Expected a declaration file: " + path);
    // Several public specifiers may point to the same declaration file.
    if (named.has(name) || (!name && files.has(path))) throw new Error("Duplicate entry " + (name || input));
    environment?.entry(name, path);
    files.add(path);
    if (name) named.set(name, path);
  }
  if (!files.size) {
    throw new Error("Usage: node declarations.mjs [--environment] [--project tsconfig.json [--package path/package.json] [--node-modules directory]] " +
      "[[module=]path.d.ts | module=path/package.json ...]");
  }
  const program = ts.createProgram([...files], options, host);
  const error = program.getSyntacticDiagnostics()[0];
  if (error) throw new Error(ts.flattenDiagnosticMessageText(error.messageText, "\n"));
  const checker = program.getTypeChecker();
  const types = Object.create(null);
  const ids = new Map();
  const admitted = new Map();
  let truncated = 0;
  const pending = [];
  const overloadGroups = [];
  const external = s => s.declarations?.length && s.declarations.every(d => !program.isSourceFileDefaultLibrary(d.getSourceFile()));

  // +spec=Only an unaugmented global from the default library supplies
  // collection slots. Aliases preserve its identity, local names do not.
  // +link=component://docs/frontend/typescript.md#声明环境
  const collections = new Map();
  for (const [name, width] of [["Map", 2], ["ReadonlyMap", 2], ["Set", 1], ["ReadonlySet", 1]]) {
    const symbol = checker.resolveName(name, undefined, ts.SymbolFlags.Type, false);
    if (symbol?.declarations?.length && symbol.declarations.every(d => program.isSourceFileDefaultLibrary(d.getSourceFile()))) {
      collections.set(symbol, width);
    }
  }

  function primitive(t) {
    if (t.flags & ts.TypeFlags.StringLike) return "string";
    if (t.flags & ts.TypeFlags.NumberLike) return "number";
    if (t.flags & ts.TypeFlags.BooleanLike) return "boolean";
  }

  // +spec=Preserve the union when the non-null types differ. A checker
  // constraint alone can discard an any branch or depend on inference.
  // +link=component://docs/frontend/typescript.md#声明环境
  function ref(t, depth = 0, position = "value") {
    let alternatives;
    if (t.isUnion()) {
      alternatives = t.types;
    } else if (t.flags & ts.TypeFlags.Conditional) {
      // Ask the checker to instantiate both arms. If either is still
      // deferred, the summary cannot prove the result.
      checker.getBaseConstraintOfType(t);
      if (!t.resolvedTrueType || !t.resolvedFalseType) return "?";
      alternatives = [t.resolvedTrueType, t.resolvedFalseType].flatMap(a => a.isUnion() ? a.types : [a]);
    } else {
      return singleRef(t, depth, position);
    }
    const values = alternatives.filter(a => !(a.flags & (ts.TypeFlags.Null | ts.TypeFlags.Undefined)));
    const nullable = values.length !== alternatives.length;
    if (!values.length || (nullable && position !== "value")) return "?";
    const first = values[0], kind = primitive(first);
    const shared = values.every(a => a === first || (kind && primitive(a) === kind));
    if (!shared && !t.isUnion()) return "?";
    const value = singleRef(shared ? first : checker.getNonNullableType(t), depth, position);
    return nullable && value !== "?" ? "Nullable<" + value + ">" : value;
  }

  // +spec=The checker supplies common union members and the combined
  // intersection surface. Every constituent must be a declared object.
  // +link=component://docs/frontend/typescript.md#声明环境
  function declaredObject(t) {
    if (t.isUnionOrIntersection()) return t.types.every(declaredObject);
    return (t.flags & ts.TypeFlags.Object) && t.symbol && external(t.symbol);
  }

  // Model identity follows the instantiated checker type. A breadth-first
  // worklist shares cycles and bounds expansion of recursive generics.
  function singleRef(t, depth, position) {
    const kind = primitive(t);
    if (kind) return kind;
    if (t.isThisType) t = t.getConstraint();
    if (!t || (!(t.flags & ts.TypeFlags.Object) && !t.isUnionOrIntersection())) return "?";
    if (ids.has(t)) return ids.get(t);
    // +spec=A single container wraps a reference without adding a member
    // traversal. At the expansion limit its element may still be a known ID.
    // +link=component://docs/frontend/typescript.md#声明环境
    if (position === "value" && checker.isArrayType(t)) {
      const element = checker.getTypeArguments(t)[0];
      return element ? ref(element, depth, "element") + "[]" : "?";
    }
    if (position === "value" && t.symbol?.name === "Promise" && !external(t.symbol)) {
      const value = checker.getTypeArguments(t)[0];
      return value ? "Promise<" + ref(value, depth, "element") + ">" : "?";
    }
    const width = collections.get(t.symbol);
    if (width && position !== "argument" && (t.objectFlags & ts.ObjectFlags.Reference)) {
      const args = checker.getTypeArguments(t);
      if (args.length !== width) return "?";
      // +spec=An opaque application cannot consume another declaration's
      // expansion budget. Only newly queued arguments belong to this attempt.
      // +link=component://docs/frontend/typescript.md#声明环境
      const start = pending.length;
      const refs = args.map(a => ref(a, depth, "argument"));
      if (!refs.includes("?")) return t.symbol.name + "<" + refs.join(",") + ">";
      while (pending.length > start) {
        const { t } = pending.pop();
        ids.delete(t);
        const owner = t.aliasSymbol ?? t.symbol;
        if (owner) {
          const count = admitted.get(owner);
          if (count === 1) admitted.delete(owner);
          else admitted.set(owner, count - 1);
        }
      }
      return "?";
    }
    if (depth > 2 || !declaredObject(t)) return "?";
    // +spec=Bound new member instantiations per declaration before asking
    // the checker to expand them. Root types and known IDs always survive.
    // +link=component://docs/frontend/typescript.md#声明环境
    const owner = t.aliasSymbol ?? t.symbol;
    const count = admitted.get(owner) ?? 0;
    if (depth > 0 && count >= typesPerDeclaration) {
      truncated++;
      return "?";
    }
    if (!t.getProperties().length) return "?";
    if (owner) admitted.set(owner, count + 1);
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
      // A synthetic signature can borrow its declaration from one branch.
      const self = method && !s.compositeSignatures && decl?.type && ts.isThisTypeNode(decl.type);
      const result = self ? "this" : ref(type, depth);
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
    if (alternatives.length > 1) {
      refineInputs(checker, signatures, alternatives);
      overloadGroups.push(alternatives);
    }
    return { common: "?", alternatives };
  }

  // +spec=Context flows into an implementation before its body is typed.
  // Check the original parameter types, before erasing literals and aliases.
  // +link=component://docs/frontend/typescript.md#声明环境
  function contextParameters(signatures, depth, keepCallable = false, receiverArgument) {
    const width = signatures[0].getParameters().length;
    if (signatures.some(s => !s.getDeclaration() || s.typeParameters?.length ||
        s.getParameters().length !== width || s.getDeclaration().parameters.some(p => p.dotDotDotToken))) return;
    const inputs = signatures.map(s => s.getParameters().map(p => checker.getTypeOfSymbolAtLocation(p, s.getDeclaration())));
    const parameters = inputs[0].map((t, index) => {
      if (inputs.some(row => row[index] !== t)) return { type: "?" };
      if (t === receiverArgument) return { type: "?", receiverArgument: true };
      const value = checker.getNonNullableType(t);
      const type = ref(value, depth);
      return value !== t && type !== "?" ? { type, nullable: true } : { type };
    });
    if (keepCallable || parameters.some(p => p.type !== "?" || p.receiverArgument)) return parameters;
  }

  // +spec=Carry the selected member through a single result type argument.
  // The consuming method must use that same instantiated checker type.
  // +link=component://docs/frontend/typescript.md#声明环境
  const indexedResults = new Map();
  function indexedResult(signature) {
    const decl = signature.getDeclaration();
    if (!decl || signature.typeParameters?.length !== 2 || signature.minArgumentCount !== 2 ||
        decl.parameters.length !== 2 || decl.parameters.some(p => p.dotDotDotToken)) return;
    const [owner, key] = signature.typeParameters;
    const constraint = decl.typeParameters?.[1]?.constraint;
    if (!constraint || !ts.isTypeOperatorNode(constraint) || constraint.operator !== ts.SyntaxKind.KeyOfKeyword ||
        checker.getTypeAtLocation(constraint.type) !== owner) return;
    const params = signature.getParameters();
    if (checker.getTypeOfSymbolAtLocation(params[0], decl) !== owner ||
        checker.getTypeOfSymbolAtLocation(params[1], decl) !== key) return;
    const result = signature.getReturnType();
    if (!(result.objectFlags & ts.ObjectFlags.Reference)) return;
    const args = checker.getTypeArguments(result);
    if (args.length !== 1) return;
    let selection = args[0];
    // Extract<T[K], (...args: any[]) => any> retains every callable.
    // Narrower filters can reject the selected signature.
    if (selection.aliasSymbol?.name === "Extract" && !external(selection.aliasSymbol)) {
      const [input, filter] = selection.aliasTypeArguments;
      const calls = filter.getCallSignatures();
      const fn = calls[0]?.getDeclaration();
      if (calls.length !== 1 || !fn || !ts.isFunctionTypeNode(fn) || filter.getProperties().length ||
          fn.parameters.length !== 1 || fn.type.kind !== ts.SyntaxKind.AnyKeyword) return;
      const rest = fn.parameters[0];
      if (!rest.dotDotDotToken || !rest.type || !ts.isArrayTypeNode(rest.type) ||
          rest.type.elementType.kind !== ts.SyntaxKind.AnyKeyword) return;
      selection = input;
    }
    if (!(selection.flags & ts.TypeFlags.IndexedAccess) ||
        selection.objectType !== owner || selection.indexType !== key) return;
    return args[0];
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
        const argument = calls.length === 1 && ids.has(calls[0].getReturnType()) && indexedResult(calls[0]);
        if (argument) {
          indexedResults.set(calls[0].getReturnType(), argument);
          out.indexedResult = true;
        }
        const parameters = contextParameters(calls, 0);
        if (parameters) out.parameters = parameters;
        if (alternatives) out.overloads = alternatives;
      }
    }
    return out;
  }

  const exportsOf = s => Object.fromEntries(checker.getExportsOfModule(s).map(x => [x.name, binding(x)]));
  const modules = Object.create(null);
  for (const [name, path] of named) {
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
  // Ambient import aliases live in the alias space. Resolve their target
  // through binding() without admitting imports local to a module.
  const spaces = ts.SymbolFlags.Value | ts.SymbolFlags.Type | ts.SymbolFlags.Namespace | ts.SymbolFlags.Alias;
  for (const s of checker.getSymbolsInScope(lib, spaces)) {
    if (external(s)) globals[s.name] = binding(s);
  }
  // +spec=Only a parameter owned by the open declaration can refer
  // to a receiver slot. Instantiated arguments and method-local parameters
  // must never acquire that meaning from their spelling or constraint.
  // +link=component://docs/frontend/typescript.md#声明环境
  function receiverResult(slots, value) {
    if (!slots?.length) return;
    const parts = value.isUnion() ? value.types : [value];
    const present = parts.filter(p => !(p.flags & (ts.TypeFlags.Null | ts.TypeFlags.Undefined)));
    if (present.length !== 1) return;
    let type = present[0];
    if (checker.isArrayType(type) || (type.symbol?.name === "Promise" && !external(type.symbol))) {
      [type] = checker.getTypeArguments(type);
    }
    const index = slots.indexOf(type);
    if (index < 0 || !(type.flags & ts.TypeFlags.TypeParameter)) return;
    return { typeParameter: index + 1, ...(parts.length > 1 && { nullable: true }) };
  }

  for (const { id, t, depth } of pending) {
    const methods = Object.create(null), properties = Object.create(null), overloads = Object.create(null);
    const optionalProperties = Object.create(null), parameters = Object.create(null);
    const literals = Object.create(null);
    const receiverResults = Object.create(null);
    const slots = t.aliasSymbol
      ? checker.getDeclaredTypeOfSymbol(t.aliasSymbol) === t && t.aliasTypeArguments
      : t.typeParameters;
    for (const member of t.getProperties()) {
      if (!member.declarations?.length || member.name.startsWith("__@") || member.name.startsWith("#")) continue;
      if (member.declarations.some(d => ts.getCombinedModifierFlags(d) & ts.ModifierFlags.NonPublicAccessibilityModifier)) continue;
      const value = checker.getTypeOfSymbolAtLocation(member, member.declarations[0]);
      if (member.flags & ts.SymbolFlags.Optional) {
        if (member.flags & ts.SymbolFlags.Property) {
          const projection = receiverResult(slots, value);
          if (projection) receiverResults[member.name] = projection;
          const present = checker.getNonNullableType(value);
          optionalProperties[member.name] = ref(present, depth + 1);
          const calls = present.getCallSignatures();
          if (calls.length) {
            const inputs = contextParameters(calls, depth + 1, true);
            if (inputs) parameters[member.name] = inputs;
          }
        }
        continue;
      }
      const calls = value.getCallSignatures();
      if (calls.length) {
        const { common, alternatives } = callable(calls, depth + 1, true);
        methods[member.name] = common;
        const result = calls[0].getReturnType();
        if (!alternatives && calls.every(s => s.getReturnType() === result)) {
          const projection = receiverResult(slots, result);
          if (projection) receiverResults[member.name] = projection;
        }
        const inputs = contextParameters(calls, depth + 1, false, indexedResults.get(t));
        if (inputs) parameters[member.name] = inputs;
        if (alternatives) overloads[member.name] = alternatives;
      } else {
        properties[member.name] = ref(value, depth + 1);
        const projection = receiverResult(slots, value);
        if (projection) receiverResults[member.name] = projection;
        if (value.isStringLiteral()) literals[member.name] = value.value;
        if (value.flags & ts.TypeFlags.BooleanLiteral) literals[member.name] = value.intrinsicName;
      }
    }
    types[id] = { methods, properties };
    if (Object.keys(receiverResults).length) types[id].receiverResults = receiverResults;
    if (Object.keys(literals).length) types[id].literals = literals;
    if (t.isUnion()) {
      const variants = t.types.map(part => singleRef(part, depth, "element"));
      if (t.types.every(part => ids.has(part))) types[id].variants = variants;
    }
    if (Object.keys(parameters).length) types[id].parameters = parameters;
    if (Object.keys(optionalProperties).length) types[id].optionalProperties = optionalProperties;
    if (Object.keys(overloads).length) types[id].overloads = overloads;
  }
  shareOverloadResults(types, overloadGroups);
  return { summary: { globals, modules, types }, truncated, project: environment?.finish(program) };
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const { positionals, values } = parseArgs({
    allowPositionals: true,
    options: {
      environment: { type: "boolean" },
      project: { type: "string", multiple: true },
      package: { type: "string", multiple: true },
      "node-modules": { type: "string", multiple: true },
    },
  });
  const { summary, truncated, project } = compileDeclarations(positionals, values);
  if (truncated) {
    process.stderr.write(`Warning: ${truncated} type references truncated at ${typesPerDeclaration} types per declaration\n`);
  }
  process.stdout.write(JSON.stringify(project ? { declarations: summary, project } : summary) + "\n");
}
