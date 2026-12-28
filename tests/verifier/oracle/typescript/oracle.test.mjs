import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { analyze } from "./oracle.mjs";

const config = JSON.stringify({ compilerOptions: { target: "ES2022", module: "ESNext", moduleResolution: "bundler", strict: true }, include: ["src"] });
const profile = { projects: [{ config: "tsconfig.json", sourceRoot: "src" }] };
function fixture(t, files) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "typescript-oracle-"));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  for (const [name, content] of Object.entries(files)) {
    const full = path.join(root, name);
    fs.mkdirSync(path.dirname(full), { recursive: true });
    fs.writeFileSync(full, content);
  }
  return root;
}
const occurrences = (o, field, name) => Object.values(o[field]).filter((x) => x.name === name);

test("compiler resolves aliases, re-exports, shorthand and signatures with UTF-8 byte sites", (t) => {
  const source = 'import { target as run } from "./barrel";\n// 中文😀\nexport function entry(cb: () => void) { const obj = { run }; run(); cb(); return obj; }';
  const root = fixture(t, { "tsconfig.json": config, "src/main.ts": source, "src/lib.ts": "export function target() {}", "src/barrel.ts": 'export {target} from "./lib";' });
  const { oracle: o } = analyze(root, profile);
  const call = occurrences(o, "calls", "run")[0];
  assert.equal(call.class, "internal");
  assert.equal(o.declarations[call.target].name, "target");
  assert.equal(call.site.start, Buffer.byteLength(source.slice(0, source.indexOf("run();"))));
  assert.equal(occurrences(o, "calls", "cb")[0].class, "runtime_dispatch");
  assert.ok(occurrences(o, "references", "run").every((x) => x.target === call.target));
  const entry = Object.values(o.declarations).find((x) => x.name === "entry");
  assert.equal(entry.span.start, Buffer.byteLength(source.slice(0, source.indexOf("function entry"))));
  assert.ok(Object.values(o.declarations).some((x) => x.name === "cb" && !x.supported));
});

test("unavailable dependencies are diagnostics and unknown; method signatures are not runtime targets", (t) => {
  const root = fixture(t, { "tsconfig.json": config, "src/main.ts": 'import { missing } from "absent-library"; interface I { run(): void; } export function use(x: I) { missing(); x.run(); }' });
  const result = analyze(root, profile);
  assert.ok(result.diagnostics.some((d) => d.code === 2307));
  assert.equal(occurrences(result.oracle, "calls", "missing")[0].class, "unknown");
  assert.equal(occurrences(result.oracle, "calls", "run")[0].class, "runtime_dispatch");
  assert.ok(Object.values(result.oracle.declarations).some((x) => x.name === "use" && x.supported));
});

test("source workspace exports resolve natively; excluded files remain inventoried", (t) => {
  const root = fixture(t, {
    "tsconfig.json": config,
    "src/main.ts": 'import { work } from "@fixture/lib"; export function entry(){ work(); }',
    "tests/ignored.ts": "throw new Error('must not execute')",
    "src/support.d.ts": "declare const support: string;",
    "lib/package.json": JSON.stringify({ name: "@fixture/lib", type: "module", exports: { ".": "./src/index.ts" } }),
    "lib/tsconfig.json": JSON.stringify({compilerOptions: {paths: {lib: ["./src/index.ts"]}}, include: ["src"]}),
    "lib/src/index.ts": "export function work() {}",
  });
  const result = analyze(root, { projects: [...profile.projects, { config: "lib/tsconfig.json", sourceRoot: "lib/src" }], workspaces: ["lib"] });
  assert.deepEqual(result.workspacePaths, {}); // A package-local alias cannot affect the caller's config.
  const call = occurrences(result.oracle, "calls", "work")[0];
  assert.equal(call.class, "internal");
  assert.equal(result.oracle.declarations[call.target].nameSite.path, "lib/src/index.ts");
  assert.equal(result.inputs.find((i) => i.path === "src/support.d.ts").state, "declaration_support");
  assert.equal(result.inputs.find((i) => i.path === "tests/ignored.ts").state, "outside_source_roots");
  assert.ok(result.inputs.some((i) => i.path === "lib/package.json" && i.state === "configuration"));
});

test("syntax failure cannot become an empty oracle", (t) => {
  const root = fixture(t, { "tsconfig.json": config, "src/broken.ts": "export function {" });
  assert.throws(() => analyze(root, profile), /syntax diagnostics/);
});

test("module qualifiers are separate; merged type/value symbols are not guessed", (t) => {
  const root = fixture(t, { "tsconfig.json": config,
    "src/main.ts": 'import * as lib from "./lib"; interface Same {} const Same = 1; function use(x: Same){ return Same + lib.work(); }',
    "src/lib.ts": "export function work(){ return 1; }" });
  const result = analyze(root, profile);
  assert.ok(Object.values(result.oracle.excludedReferences).some((r) => r.name === "lib"));
  const refs = occurrences(result.oracle, "references", "Same");
  assert.equal(refs.length, 2);
  assert.ok(refs.every((r) => r.class === "unknown" && r.reason === "multiple_declarations"));
  assert.deepEqual(Object.values(result.oracle.declarations).filter((d) => d.name === "Same").map((d) => d.kind).sort(), ["Interface", "Variable"]);
});


test("constructors and computed names remain in the independent declaration inventory", (t) => {
  const root = fixture(t, { "tsconfig.json": config, "src/main.ts": "export class Box { constructor(readonly value: string) {} [Symbol.iterator]() { return [][Symbol.iterator](); } }" });
  const { oracle } = analyze(root, profile);
  const declarations = Object.values(oracle.declarations);
  const constructor = declarations.find((d) => d.name === "constructor");
  assert.equal(constructor.kind, "Constructor");
  assert.equal(constructor.supported, true);
  assert.ok(declarations.some((d) => d.reason === "computed_name" && d.name === "[Symbol.iterator]"));
  assert.ok(declarations.some((d) => d.name === "value" && d.reason === "parameter"));
});

test("class expressions keep their own declaration sites apart from the variable", (t) => {
  const source = "const A = class /* name */ { constructor() {} }; const B = class Inner {};";
  const root = fixture(t, { "tsconfig.json": config, "src/main.ts": source });
  const { oracle } = analyze(root, profile);
  const declarations = Object.values(oracle.declarations);
  const classes = declarations.filter((d) => d.kind === "Class" && d.supported);
  assert.deepEqual(classes.map((d) => d.name), ["class", "Inner"]);
  assert.equal(classes[0].nameSite.start, source.indexOf("class"));
  assert.equal(classes[0].nameSite.end, source.indexOf("class") + "class".length);
  assert.equal(source.slice(classes[0].span.start, classes[0].span.end), "class /* name */ { constructor() {} }");
  assert.deepEqual(declarations.filter((d) => d.kind === "Variable").map((d) => d.name), ["A", "B"]);
});

test("new names the class and invokes its own constructor implementation", (t) => {
  const root = fixture(t, {
    "tsconfig.json": config,
    "src/main.ts": 'class Box { constructor(x: string); constructor(x: string) {} } class Sub extends Box {} new Box("x"); new Sub("y");',
  });
  const { oracle } = analyze(root, profile);
  const [box, sub] = Object.values(oracle.calls);
  const implementation = oracle.declarations[box.target];
  assert.equal(implementation.kind, "Constructor");
  assert.equal(implementation.supported, true);
  assert.equal(oracle.declarations[sub.target].name, "Sub");
  const ref = Object.values(oracle.references).find((r) => r.name === "Box" && r.site.start > box.site.start);
  assert.equal(oracle.declarations[ref.target].kind, "Class");
});

test("file module identities and imports come from compiler sources", (t) => {
 const root=fixture(t,{"tsconfig.json":config,"src/main.ts":'import {work} from "./nested/lib"; work(); work();',"src/nested/lib.ts":"export function work(){}"});
 const {oracle:o}=analyze(root,profile);
 assert.equal(o.organizations["unit:src/nested/lib.ts"].qualifiedName,"src/nested/lib");
 assert.equal(Object.values(o.imports)[0].target,"unit:src/nested/lib.ts");
 const calls=Object.values(o.calls);assert.equal(calls.length,2);assert.notEqual(keyForTest(calls[0].site),keyForTest(calls[1].site));
 assert.equal(calls[0].target,calls[1].target);
});
const keyForTest = s => `${s.path}:${s.start}:${s.end}`;

test("JavaScript sources require an explicit profile and retain compiler binding answers", (t) => {
 const root=fixture(t,{
  "tsconfig.json":JSON.stringify({compilerOptions:{allowJs:true,checkJs:true,module:"ESNext",moduleResolution:"bundler"},include:["src"]}),
  "src/control.ts":"export function control(){}",
  "src/main.js":'import {work as run} from "./lib.js"; run();',
  "src/lib.js":"export function work(){}",
 });
 const tsOnly=analyze(root,profile);
 assert.ok(tsOnly.inputs.every(i=>!i.path.endsWith(".js")));
 const js=analyze(root,{...profile,includeJavaScript:true});
 const call=occurrences(js.oracle,"calls","run")[0];
 assert.equal(call.class,"internal");
 assert.equal(js.oracle.declarations[call.target].span.path,"src/lib.js");
 assert.equal(js.inputs.filter(i=>i.state==="included").length,3);
});

test("a shorthand binding reads the source property and introduces a distinct local", (t) => {
  const source = "interface Item { key: string } function read(item: Item) { const { key, ...rest } = item; return key; }";
  const root = fixture(t, { "tsconfig.json": config, "src/main.ts": source });
  const { oracle: o } = analyze(root, profile);
  const keys = occurrences(o, "references", "key");
  assert.deepEqual(keys.map((use) => o.declarations[use.target].kind), ["Property", "Variable"]);
  assert.equal(occurrences(o, "references", "rest").length, 0);
});

test("inline type imports retain the compiler module and declaration separately", (t) => {
  const root = fixture(t, {
    "tsconfig.json": config,
    "src/use.ts": 'type T = import("./lib").Item; const load = () => import("./lib");',
    "src/lib.ts": "export interface Item {}",
  });
  const { oracle: o } = analyze(root, profile);
  const imports = occurrences(o, "imports", "./lib");
  assert.equal(imports.length, 1);
  assert.equal(imports[0].target, "unit:src/lib.ts");
  assert.equal(o.declarations[occurrences(o, "references", "Item")[0].target].name, "Item");
});

test("a parameter property exposes a member, an ordinary constructor argument does not", (t) => {
  const root = fixture(t, {
    "tsconfig.json": config,
    "src/main.ts": "class Worker { constructor(private readonly job: string, other: string) { console.log(job, other); } read(){ return this.job; } }",
  });
  const { oracle: o } = analyze(root, profile);
  const jobs = occurrences(o, "references", "job");
  assert.equal(jobs.length, 2);
  assert.equal(jobs[0].target, jobs[1].target);
  assert.equal(o.declarations[jobs[0].target].kind, "Parameter");
  assert.equal(o.declarations[jobs[0].target].parameterProperty, true);
  const other = o.declarations[occurrences(o, "references", "other")[0].target];
  assert.equal(other.kind, "Parameter");
  assert.equal(other.parameterProperty, undefined);
});

test("function-valued keys own their bodies independently of runtime dispatch", (t) => {
  const source = 'function work() {} const key = "dynamic"; const obj = { run: () => work(), read: function(){work()}, plain: work, [key]: () => work() }; obj.run();';
  const root = fixture(t, { "tsconfig.json": config, "src/main.ts": source });
  const { oracle: o } = analyze(root, profile);
  const keys = Object.values(o.declarations).filter(d => d.kind === "Property" && d.supported);
  assert.deepEqual(keys.map(d => d.name).sort(), ["read", "run"]);
  assert.equal(occurrences(o, "calls", "run")[0].class, "runtime_dispatch");
  assert.equal(occurrences(o, "calls", "work").filter(c => c.class === "internal").length, 3);
});

test("deferred functions have independent anchors without duplicating named or inline owners", (t) => {
  const source = "const a = () => 1; each(() => 2); const b = { run: () => 3 }; const xs = [() => 4, function* () { yield 5 }]; function make(){ return () => 6 }";
  const root = fixture(t, { "tsconfig.json": config, "src/main.ts": source });
  const { oracle: o } = analyze(root, profile);
  const anchors = Object.values(o.declarations).filter(d => d.kind === "Function" && d.supported);
  assert.deepEqual(anchors.map(d => d.name), ["=>", "function", "make", "=>"]);
  assert.equal(anchors[0].nameSite.start, source.indexOf("=> 4"));
  assert.equal(anchors[3].nameSite.start, source.indexOf("=> 6"));
});

test("a field owns its initializer function, which owns nested functions", (t) => {
  const source = "class Task { #run = (() => () => 1); }";
  const root = fixture(t, { "tsconfig.json": config, "src/main.ts": source });
  const { oracle } = analyze(root, profile);
  const [outer, inner] = Object.values(oracle.declarations).filter(d => d.kind === "Function");
  const owner = oracle.owners[keyForTest(outer.nameSite)];
  assert.equal(oracle.declarations[owner].name, "#run");
  assert.equal(oracle.owners[keyForTest(inner.nameSite)], undefined);
});

test("diagnostic scope preserves signatures separately from call target scoring", (t) => {
  const root = fixture(t, {
    "tsconfig.json": config,
    "src/api.ts": "export interface API { run(): void } export function start() {}",
    "src/main.ts": 'import { API, start } from "./api"; export function use(api: API){ start(); api.run(); [1].map(x => x); absent(); }',
  });
  const { oracle } = analyze(root, profile);
  const call = (name) => occurrences(oracle, "calls", name)[0];
  assert.equal(call("start").scope, "cross_document");
  assert.equal(call("start").signature, "body");
  assert.equal(call("run").scope, "cross_document");
  assert.equal(call("run").signature, "signature");
  assert.equal(call("run").class, "runtime_dispatch");
  assert.equal(call("map").scope, "builtin");
  assert.equal(occurrences(oracle, "references", "map")[0].scope, "builtin");
  assert.equal(call("absent").scope, "unknown");
});
