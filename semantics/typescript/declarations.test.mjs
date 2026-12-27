import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { declarations } from "./declarations.mjs";

// +case=Only unanimous overloads provide results. Type-only re-exports
// preserve their type without providing a constructor.
// +link=component://docs/frontend/typescript.md#声明环境
test("compile ambient and named declarations without evaluating a package", t => {
  const dir = mkdtempSync(join(tmpdir(), "declarations-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const host = join(dir, "host.d.ts");
  const entry = join(dir, "tools.d.ts");
  writeFileSync(host, `declare const runtime: { args: string[] }
    declare module "host:system" { export function label(): string }
    declare module "*.txt" { const value: string; export default value }`);
  writeFileSync(entry, `declare class Hidden { value: number }
    export type { Hidden }
    export class Tool {
      private secret: string
      optional?: number
      add(value: string): this
      add(value: number): this
      select<T>(): T
      fetch(): Promise<string>
      text(): string
      mixed(): string
      mixed(value: string): this
    }
    export function identity<T>(input: T): T
    export function create(): Tool`);
  const { globals, modules, types } = declarations([host, "tools=" + entry]);
  assert.equal(globals.Array, undefined);
  assert.equal(globals.Tool, undefined);
  assert.equal(types[globals.runtime.value].properties.args, "string[]");
  assert.equal(modules["host:system"].label.call, "string");
  assert.equal(modules["*.txt"], undefined);
  const { Tool, Hidden, create } = modules.tools;
  assert.ok(Hidden.type);
  assert.equal(Hidden.construct, undefined);
  assert.equal(Tool.construct, Tool.type);
  assert.equal(create.call, Tool.type);
  assert.deepEqual(Object.keys(types[Tool.type].properties), []);
  assert.deepEqual({ ...types[Tool.type].optionalProperties }, { optional: "number" });
  assert.equal(types[Tool.type].methods.add, "this");
  assert.equal(modules.tools.identity.overloads[0].identity, true);
  assert.equal(types[Tool.type].overloads.select[0].typeParameter, 1);
  assert.deepEqual(types[Tool.type].overloads.mixed, [
    { min: 0, max: 0, result: "string" },
    { min: 1, max: 1, result: "this" },
  ]);
  assert.equal(types[Tool.type].methods.fetch, "Promise<string>");
  assert.equal(types[Tool.type].methods.text, "string");
  assert.equal(types[Tool.type].methods.mixed, "?");
  assert.throws(() => declarations([host, host]), /Duplicate/);
  assert.throws(() => declarations(["code.ts"]), /declaration file/);
});

function compileModels(t, source) {
  const dir = mkdtempSync(join(tmpdir(), "declarations-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const entry = join(dir, "models.d.ts");
  writeFileSync(entry, source);
  return declarations(["models=" + entry]);
}

// +case=Recursive return models can agree without sharing a checker type.
// Preserve the original overload ranges and keep distinguishable results apart.
// +link=component://docs/frontend/typescript.md#声明环境
test("share equivalent declaration results only across overlapping overloads", t => {
  const { modules, types } = compileModels(t, `
    export interface Left { next: Left; read(): string; again(): this }
    export interface Right { again(): this; read(): string; next: Right }
    export interface Other { next: Other; read(): number; again(): this }
    export function make(x: number): Left
    export function make(x?: string): Right
    export function make(x: boolean, y: string): Other
    export function separate(): Left
    export function separate(x: string): Right
    export function get<T>(value: T): T
    export function get(value: number): Left
    export interface Factory {
      list(...values: number[]): Left[]
      list(value: string): Right[]
      list(value: boolean, count: number): Promise<Left>
    }
  `);
  const { Left, Right, Other, make, separate, get, Factory } = modules.models;
  assert.notEqual(Left.type, Right.type);
  assert.equal(types[Right.type].properties.next, Right.type);
  assert.equal(make.call, "?");
  assert.deepEqual(make.overloads.map(s => [s.min, s.max]), [[1, 1], [0, 1], [2, 2]]);
  assert.equal(make.overloads[0].result, make.overloads[1].result);
  assert.ok([Left.type, Right.type].includes(make.overloads[0].result));
  assert.equal(make.overloads[2].result, Other.type);
  assert.notEqual(make.overloads[0].result, Other.type);
  assert.deepEqual(separate.overloads.map(s => s.result), [Left.type, Right.type]);
  assert.deepEqual(get.overloads[0], { min: 1, max: 1, result: "?", typeParameter: 1, identity: true });
  const { list } = types[Factory.type].overloads;
  assert.equal(list[0].max, -1);
  assert.equal(list[0].result, Left.type + "[]");
  assert.equal(list[0].result, list[1].result);
  assert.equal(list[2].result, "Promise<" + Left.type + ">");
});

// +case=Differences reachable through a cycle, a container or a method signature
// must survive refinement even when the immediately visible names match.
test("distinguish nested member and generic overload contracts", t => {
  const { modules } = compileModels(t, `
    export interface A { child: Promise<C>; t0: number }
    export interface B { child: Promise<D>; t0: number }
    export interface C { parent: A; map<T>(x: T): T }
    export interface D { parent: B; map<T>(x: number): T }
    export interface E { child: Promise<C>; t1: number }
    export interface F { child: Promise<C>; t0(): number }
    export function pick(x: string): A
    export function pick(x: number): B
    export function pick(x: boolean): E
    export function pick(x: Date): F
  `);
  const { pick, A, B, E, F } = modules.models;
  assert.deepEqual(pick.overloads.map(s => s.result), [A.type, B.type, E.type, F.type]);
});

// +case=An unfinished partition cannot justify merging still-indistinguishable roots.
test("keep distinct results when refinement exceeds its budget", t => {
  const chain = Array.from({ length: 40 }, (_, i) =>
    `export interface Link${i} { next: ${i === 39 ? "string" : "Link" + (i + 1)} }`).join("\n");
  const { modules: { models } } = compileModels(t, `
    ${chain}
    export function select(value: number): Link0
    export function select(value: string): Link1
  `);
  assert.deepEqual(models.select.overloads.map(s => s.result), [models.Link0.type, models.Link1.type]);
});

// +case=An ambient namespace alias exposes only its public value members.
// A module-local import is never a global.
// +link=component://docs/frontend/typescript.md#声明环境
test("follow global import aliases without exporting module-local names", t => {
  const dir = mkdtempSync(join(tmpdir(), "declarations-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const module = join(dir, "service.d.ts");
  const host = join(dir, "host.d.ts");
  writeFileSync(module, `declare module "service" {
    interface Response { status: number }
    export function request(): Response
  }`);
  writeFileSync(host, `import * as Local from "service";
    import type * as OnlyTypes from "service";
    declare global { export import Client = Local; export import Shape = OnlyTypes; }`);
  const { globals, types, modules } = declarations([module, host]);
  assert.equal(globals.Local, undefined);
  assert.equal(globals.Shape.value, undefined);
  assert.equal(globals.Client.namespace, true);
  const result = types[globals.Client.value].methods.request;
  assert.equal(result, modules.service.request.call);
  assert.equal(types[result].properties.status, "number");
});

// +case=Use import conditions for the requested public names. Neither
// private paths nor another package's declarations can back a missing export.
// +link=component://docs/frontend/typescript.md#声明环境
test("resolve explicit root and subpath declaration entries", t => {
  const dir = mkdtempSync(join(tmpdir(), "declarations-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const manifest = join(dir, "package.json");
  const entry = name => name + "=" + manifest;
  writeFileSync(manifest, JSON.stringify({
    name: "@demo/tools", types: "./hidden.d.ts",
    exports: {
      ".": { import: { types: "./root.d.mts", default: "./runtime.mjs" }, require: "./hidden.d.ts" },
      "./alias": "./root.d.mts",
      "./feature/*": { types: "./*.d.ts" },
      "./hidden": null,
    },
  }));
  writeFileSync(join(dir, "root.d.mts"), "export function root(): string");
  writeFileSync(join(dir, "item.d.ts"), "export function item(): number");
  writeFileSync(join(dir, "hidden.d.ts"), "export function hidden(): boolean");
  const { modules } = declarations(["@demo/tools", "@demo/tools/alias", "@demo/tools/feature/item"].map(entry));
  assert.equal(modules["@demo/tools"].root.call, "string");
  assert.equal(modules["@demo/tools/alias"].root.call, "string");
  assert.equal(modules["@demo/tools/feature/item"].item.call, "number");
  assert.equal(modules["@demo/tools/hidden"], undefined);
  assert.throws(() => declarations([entry("@demo/tools/hidden")]), /No declaration/);
  assert.throws(() => declarations([entry("@demo/tools/../item")]), /Invalid package/);
  assert.throws(() => declarations([entry("@demo/other")]), /Invalid package/);
  writeFileSync(manifest, JSON.stringify({ name: "legacy", typings: "./item.d.ts" }));
  assert.equal(declarations([entry("legacy")]).modules.legacy.item.call, "number");
});

function workspace(t) {
  const dir = mkdtempSync(join(tmpdir(), "declarations-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return (name, contents) => {
    const path = join(dir, name);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, typeof contents === "string" ? contents : JSON.stringify(contents));
    return path;
  };
}

// +case=Project selection includes source files outside the config directory.
// Repeated projects, imports and package manifests yield one sorted entry per name.
// +link=component://docs/frontend/typescript.md#声明环境
test("select public declarations from workspace source imports", t => {
  const write = workspace(t);
  const core = write("core/package.json", { name: "core", types: "index.d.ts" });
  write("core/index.d.ts", "export function create(): number");
  const tools = write("tools/package.json", {
    name: "@demo/tools", exports: { "./*": { types: "./*.d.ts" }, "./hidden": null },
  });
  const names = ["dynamic", "export", "import", "side", "type", "view"];
  for (const name of [...names, "unused"]) write("tools/" + name + ".d.ts", "export interface Row { id: string }");
  write("base.json", { compilerOptions: { allowJs: true }, include: ["app/**/*"], exclude: ["app/ignored.ts"] });
  const app = write("app/tsconfig.json", { extends: "../base.json" });
  write("app/main.tsx", `
    import { create } from "core"
    import type { Row } from "@demo/tools/import"
    export type { Row as View } from "@demo/tools/export"
    type T = import("@demo/tools/type").Row
    import io = require("@demo/tools/hidden")
    export const view = <div>{create()}</div>
    async function load(name: string) {
      await import("@demo/tools/dynamic")
      await import("@demo/tools/" + name)
    }
    import "./ignored"
    import "core-extra"
    import "@demo/tools-extra"
    throw new Error("do not execute")
  `);
  write("app/side.js", 'import "@demo/tools/side"; require("@demo/tools/hidden")');
  write("app/ignored.ts", 'import "@demo/tools/hidden"');
  write("app/ambient.d.ts", 'import "@demo/tools/hidden"');
  const testProject = write("config/tests.json", { files: ["../tests/check.mts"] });
  write("tests/check.mts", 'export * from "@demo/tools/view"; import "core"');
  const globals = write("globals.d.ts", "declare const title: string");
  const cli = fileURLToPath(new URL("./declarations.mjs", import.meta.url));
  const run = (a, b, x, y) => execFileSync(process.execPath, [
    cli, globals, "--project", a, "--project", b, "--project", b,
    "--package", x, "--package", y, "--package", x,
  ], { encoding: "utf8" });
  const json = run(app, testProject, tools, core);
  assert.equal(json, run(testProject, app, core, tools));
  const entries = names.map(name => "@demo/tools/" + name + "=" + tools);
  assert.equal(json, JSON.stringify(declarations([globals, ...entries, "core=" + core])) + "\n");
});

// +case=Only direct imports select installed manifests. Manual and installed
// selections must generate the same summary, including scoped subpaths.
// +link=component://docs/frontend/typescript.md#声明环境
test("select installed declarations from one explicit directory", t => {
  const write = workspace(t);
  const project = write("app/tsconfig.json", { files: ["main.ts"] });
  write("app/main.ts", `
    import { run } from "lib"
    export { run } from "lib"
    import type { Item } from "@demo/tools/feature"
    import "extra"
    import "missing"
    import "./local"
    import "../outside"
    import "@demo/../outside"
    import "node:fs"
    throw new Error("must never execute")
  `);
  const lib = write("deps/lib/package.json", { name: "lib", types: "entry.d.ts" });
  write("deps/lib/entry.d.ts", "export function run(): number");
  const tools = write("deps/@demo/tools/package.json", { name: "@demo/tools", exports: { "./feature": "./view.d.mts" } });
  write("deps/@demo/tools/view.d.mts", "export interface Item { label: string }");
  const extra = write("vendor/extra/package.json", { name: "extra" });
  write("vendor/extra/index.d.ts", "export const ready: boolean");
  const globals = write("runtime.d.ts", "declare const title: string");
  for (const name of ["deps/unused", "deps/outside", "deps/local", "app/node_modules/missing", "node_modules/missing"]) {
    write(name + "/package.json", "invalid JSON");
  }
  const root = dirname(dirname(lib));
  const manual = declarations([globals], { project: [project], package: [extra, tools, lib] });
  const cli = fileURLToPath(new URL("./declarations.mjs", import.meta.url));
  const installed = execFileSync(process.execPath, [
    cli, "--project", project, "--node-modules", root, "--package", extra, globals,
  ], { encoding: "utf8" });
  assert.equal(installed, JSON.stringify(manual) + "\n");
  const selection = { project: [project], "node-modules": [root] };
  assert.deepEqual(Object.keys(declarations([], selection).modules), ["@demo/tools/feature", "lib"]);
  assert.deepEqual(declarations(["lib=" + lib], selection), declarations(["lib=" + lib], {
    project: [project], package: [tools, lib],
  }));
});

// +case=The portable environment contains only selected declaration inputs.
// Project source, unrelated packages and ambient packages unique to one
// project stay out of the checker.
// +link=component://docs/frontend/typescript.md#声明环境
test("derive a portable checker environment from project imports and shared types", t => {
  const write = workspace(t);
  const cli = fileURLToPath(new URL("./declarations.mjs", import.meta.url));
  const app = write("app/tsconfig.json", { files: ["a.ts"], compilerOptions: { types: ["runtime", "app"] } });
  const tests = write("test/tsconfig.json", { files: ["b.ts"], compilerOptions: { types: ["runtime"] } });
  write("app/a.ts", 'import {read} from "@demo/lib/io"; throw new Error("private app source")');
  write("test/b.ts", 'export * from "@demo/lib/io"');
  const manifest = write("node_modules/@demo/lib/package.json", {
    name: "@demo/lib", exports: { "./io": { types: "./io.d.mts" } },
  });
  write("node_modules/@demo/lib/io.d.mts", 'export {read} from "./read.mjs"');
  write("node_modules/@demo/lib/read.d.mts", "export declare function read(): number");
  write("node_modules/@demo/lib/hidden.d.ts", "export declare const hidden: number");
  write("node_modules/@demo/lib/main.js", "throw new Error('do not execute')");
  write("node_modules/unused/package.json", "invalid JSON");
  const ambient = write("node_modules/@types/runtime/index.d.ts", '/// <reference types="base" />\ndeclare const runtimeName: string');
  write("node_modules/@types/base/package.json", { name: "@types/base", typesVersions: { "*": { "*": ["v/*"] } } });
  write("node_modules/@types/base/v/index.d.ts", '/// <reference types="runtime" />\ndeclare const baseName: string');
  write("node_modules/@types/app/index.d.ts", "declare const appOnly: number");
  const modules = dirname(dirname(dirname(manifest)));
  const output = execFileSync(process.execPath, [
    cli, "--environment", "--project", app, "--project", tests, "--node-modules", modules,
  ], { encoding: "utf8" });
  const env = JSON.parse(output);
  assert.deepEqual(env.declarations, JSON.parse(JSON.stringify(declarations([ambient, "@demo/lib/io=" + manifest]))));
  assert.deepEqual(env.project.paths, { "@demo/lib/io": ["/node_modules/@demo/lib/io.d.mts"] });
  assert.deepEqual(env.project.roots, ["@types/runtime/index.d.ts", "@types/base/v/index.d.ts"]);
  assert.deepEqual(Object.keys(env.project.files).sort(), [
    "@demo/lib/io.d.mts", "@demo/lib/package.json", "@demo/lib/read.d.mts",
    "@types/base/package.json", "@types/base/v/index.d.ts", "@types/runtime/index.d.ts",
  ]);
  assert.equal(output.includes(dirname(modules)), false);
});

// +case=The installation directory need not be named node_modules. Both
// reference paths and imports may lead to version-specific ambient types.
test("carry type directives across declaration dependencies in a custom directory", t => {
  const write = workspace(t);
  const cli = fileURLToPath(new URL("./declarations.mjs", import.meta.url));
  const config = write("app/tsconfig.json", { files: ["app.ts"], compilerOptions: { types: ["runtime"] } });
  write("app/app.ts", "baseName.trim()");
  const entry = write("deps/@types/runtime/index.d.ts", '/// <reference path="./shared.d.ts" />');
  write("deps/@types/runtime/shared.d.ts", 'import "./nested";');
  write("deps/@types/runtime/nested.d.ts", '/// <reference types="base" />');
  write("deps/@types/base/package.json", { name: "@types/base", typesVersions: { "<6": { "*": ["v/*"] } } });
  write("deps/@types/base/v/index.d.ts", "declare const baseName: string");
  const dir = dirname(dirname(dirname(entry)));
  const env = JSON.parse(execFileSync(process.execPath, [
    cli, "--environment", "--project", config, "--node-modules", dir,
  ], { encoding: "utf8" }));
  assert.equal(env.declarations.globals.baseName.value, "string");
  assert.deepEqual(env.project.roots, ["@types/runtime/index.d.ts", "@types/base/v/index.d.ts"]);
  assert.equal(env.project.files["@types/base/v/index.d.ts"], "declare const baseName: string");
});

test("reject transitive declaration symlinks outside the environment", t => {
  const write = workspace(t);
  const cli = fileURLToPath(new URL("./declarations.mjs", import.meta.url));
  const config = write("app/tsconfig.json", { files: ["main.ts"] });
  write("app/main.ts", 'import "lib"');
  const entry = write("deps/lib/package.json", { name: "lib", types: "index.d.ts" });
  write("deps/lib/index.d.ts", 'export * from "./hidden"');
  symlinkSync(write("private.d.ts", "export const privateValue: string"), join(dirname(entry), "hidden.d.ts"));
  const run = spawnSync(process.execPath, [
    cli, "--environment", "--project", config, "--node-modules", dirname(dirname(entry)),
  ], { encoding: "utf8" });
  assert.notEqual(run.status, 0);
  assert.match(run.stderr, /outside --node-modules/);
  assert.equal(run.stdout, "");
});

// +case=Discovered packages have the same strict public-entry and version
// checks as manual packages. Links cannot import a package from outside the root.
// +link=component://docs/frontend/typescript.md#声明环境
test("reject conflicting and invalid installed package selections", t => {
  const write = workspace(t);
  const project = write("tsconfig.json", { files: ["main.ts"] });
  const lib = write("deps/lib/package.json", { name: "lib", exports: { ".": "./index.d.ts" } });
  write("deps/lib/index.d.ts", "export const value: number");
  const other = write("older/package.json", { name: "lib" });
  const root = dirname(dirname(lib));
  const selection = { project: [project], "node-modules": [root] };
  const compile = () => declarations([], selection);
  assert.throws(() => declarations([], { "node-modules": [root] }), /--project/);
  assert.throws(() => declarations([], { ...selection, "node-modules": [root, root] }), /only once/);
  assert.throws(() => declarations([], { ...selection, "node-modules": [lib] }), /directory/);
  write("main.ts", 'import "missing"');
  assert.throws(compile, /No project imports matched/);
  write("main.ts", 'import "lib"');
  assert.throws(() => declarations([], { ...selection, package: [other] }), /Conflicting manifests/);
  assert.throws(() => declarations(["lib=" + other], selection), /Conflicting declaration/);
  const linkedRoot = join(dirname(project), "linked-deps");
  symlinkSync(root, linkedRoot, "dir");
  assert.throws(() => declarations(["lib=" + lib], { project: [project], "node-modules": [linkedRoot] }), /Conflicting declaration/);
  write("main.ts", 'import "lib"; import "lib/hidden"');
  assert.throws(compile, /No declaration for lib\/hidden/);
  write("main.ts", 'import "lib/../other"');
  assert.throws(compile, /Invalid package entry/);
  write("main.ts", 'import "lib/*"');
  assert.throws(compile, /Unsupported wildcard/);
  write("deps/alias/package.json", { name: "other" });
  write("main.ts", 'import "alias"');
  assert.throws(compile, /Invalid package name/);
  symlinkSync(dirname(other), join(root, "linked"), "dir");
  write("main.ts", 'import "linked"');
  assert.throws(compile, /escapes --node-modules/);
  mkdirSync(join(root, "redirect"));
  symlinkSync(other, join(root, "redirect/package.json"));
  write("main.ts", 'import "redirect"');
  assert.throws(compile, /redirects its manifest/);
});

// +case=Collect JS import types without probing relative imports or
// installed dependencies outside the selected project files.
// +link=component://docs/frontend/typescript.md#声明环境
test("collect JSDoc imports without resolving source dependencies", t => {
  const write = workspace(t);
  const project = write("tsconfig.json", { compilerOptions: { allowJs: true }, files: ["main.js"] });
  write("main.js", `
    /** @typedef {import("lib").Row} Row */
    const a = 1
    /** @import { Row } from "lib/sub" */
    const b = 2
    import "unrelated"
    import "./ignored"
    require("lib/hidden")
  `);
  const manifest = write("lib/package.json", { name: "lib" });
  write("lib/index.d.ts", "export interface Row { id: number }");
  write("lib/sub.d.ts", "export interface Row { label: string }");
  const ignored = write("ignored.ts", "export {}");
  const unrelated = write("node_modules/unrelated/package.json", { name: "unrelated" });
  const ts = createRequire(new URL("../../tests/verifier/oracle/typescript/package.json", import.meta.url))("typescript");
  const exists = t.mock.method(ts.sys, "fileExists");
  const read = t.mock.method(ts.sys, "readFile");
  const result = declarations([], { project: [project], package: [manifest] });
  assert.deepEqual(Object.keys(result.modules), ["lib", "lib/sub"]);
  for (const { arguments: [path] } of [...exists.mock.calls, ...read.mock.calls]) {
    assert.notEqual(path, ignored);
    assert.notEqual(path, unrelated);
  }
});

// +case=An unresolved selected import or a conflicting manifest must fail
// even if another import has a usable declaration.
// +link=component://docs/frontend/typescript.md#声明环境
test("report invalid project imports without falling back to private declarations", t => {
  const write = workspace(t);
  const project = write("tsconfig.json", { files: ["main.ts"] });
  const manifest = write("lib/package.json", {
    name: "lib", exports: { ".": "./index.d.ts", "./hidden": null, "./outside": "./outside.d.ts" },
  });
  write("lib/index.d.ts", "export function run(): string");
  write("lib/hidden.d.ts", "export function secret(): string");
  symlinkSync(write("other.d.ts", "export const other: number"), join(dirname(manifest), "outside.d.ts"));
  const selection = { project: [project], package: [manifest] };
  const compile = () => declarations([], selection);
  assert.throws(compile, /Cannot read project source .*main.ts/);
  for (const path of ["hidden", "missing", "outside"]) {
    write("main.ts", 'import "lib"; import "lib/' + path + '"');
    assert.throws(compile, new RegExp("No declaration for lib/" + path));
  }
  write("main.ts", 'import "lib/*"');
  assert.throws(compile, /Unsupported wildcard package entry/);
  for (const source of [
    'import type { T } from "lib" with { "resolution-mode": "require" }',
    'type T = import("lib", { with: { "resolution-mode": "require" } }).T',
  ]) {
    write("main.ts", source);
    assert.throws(compile, /Unsupported require resolution mode for lib/);
  }
  write("main.ts", 'import "unselected"');
  assert.throws(compile, /No project imports matched/);
  const globals = write("runtime.d.ts", "declare const platform: string");
  assert.deepEqual(declarations([globals], selection), declarations([globals]));
  write("main.ts", "export const broken = ");
  assert.throws(compile, /main.ts: TS\d+/);
  write("main.ts", 'import "lib"');
  assert.equal(declarations(["lib=" + manifest], selection).modules.lib.run.call, "string");
  const linked = join(dirname(project), "linked");
  symlinkSync(dirname(manifest), linked, "dir");
  const throughLink = { project: [project], package: [join(linked, "package.json")] };
  assert.equal(declarations([], throughLink).modules.lib.run.call, "string");
  const tools = write("tools/package.json", { name: "tools" });
  write("tools/index.d.ts", "export const ready: boolean");
  const alternate = write("older/package.json", { name: "tools" });
  write("main.ts", 'import "lib"; import "tools/hidden"');
  const mixed = ["tools=" + tools];
  assert.deepEqual(Object.keys(declarations(mixed, selection).modules), ["tools", "lib"]);
  assert.throws(() => declarations([...mixed, "tools/sub=" + alternate], selection), /Conflicting declaration for tools/);
  const second = write("other/package.json", { name: "lib" });
  assert.throws(() => declarations(["lib/other=" + second], selection), /Conflicting declaration for lib/);
  assert.throws(() => declarations([], { project: [project] }), /--package/);
  assert.throws(() => declarations([], { package: [manifest] }), /--project/);
  selection.package.push(second);
  assert.throws(compile, /Conflicting manifests for lib/);
});

// +case=Optional members affect overload equivalence and cannot be
// promoted to a required field or callable.
// +link=component://docs/frontend/typescript.md#声明环境
test("distinguish optional property types in return shapes", t => {
  const { modules: { models }, types } = compileModels(t, `
    export interface A { key?: string; nested?: A; check?(): void; data?: unknown }
    export interface B { key?: number; nested?: B; data?: unknown }
    export interface C { key: string; nested?: C; data?: unknown }
    export function make(x: string): A
    export function make(x: number): B
    export function make(x: boolean): C
  `);
  const a = types[models.A.type];
  assert.deepEqual({ ...a.optionalProperties }, { key: "string", nested: models.A.type, data: "?" });
  assert.equal(a.methods.check, undefined);
  assert.deepEqual(models.make.overloads.map(s => s.result), [models.A.type, models.B.type, models.C.type]);
});

// +case=Omitting the tail only removes a later candidate with the same
// input prefix. Direct objects must satisfy every viable shape's shared tags.
// +link=component://docs/frontend/typescript.md#声明环境
test("retain overload inputs that discriminate return types", t => {
  const { modules: { models } } = compileModels(t, `
    export function choose(key: string): string
    export function choose(key: string, o?: { rich?: false }): number
    export function choose(key: number, o?: { rich: true }): boolean
    export function choose(key: string, o: string | { mode: "raw"; rich: true } | { mode?: "raw"; rich: false }): boolean
    export function choose(key: string, o: { mode: "raw" } | { other: true }): number
    export function choose<T>(key: string, o?: T): T
    export function choose(key: string, ...rest: string[]): number
  `);
  const sigs = models.choose.overloads;
  assert.deepEqual(sigs.map(s => s.min), [1, 2, 1, 2, 2, 1, 1]);
  assert.deepEqual(sigs[1].options, [{ argument: 1, property: "rich", kind: "boolean", value: "false", required: false }]);
  assert.deepEqual(sigs[2].options, [{ argument: 1, property: "rich", kind: "boolean", value: "true", required: true }]);
  assert.deepEqual(sigs[3].options, [{ argument: 1, property: "mode", kind: "string", value: "raw", required: false }]);
  assert.equal(sigs[4].options, undefined);
});

// +case=Preserve positions across conflicting parameters. A shared
// result alone does not make two callback contracts interchangeable.
// +link=component://docs/frontend/typescript.md#声明环境
test("keep common fixed inputs for contextual typing", t => {
  const { modules: { models }, types } = compileModels(t, `
    export interface Event { id: string }
    export interface A {
      handle(this: A, tag: "a", event: Event, flags?: string[]): string
      handle(this: A, tag: "b", event: Event, flags?: string[]): string
      visit: (event: Event) => void
      each<T>(value: T): void
      rest(...values: string[]): void
      vary(): void
      vary(x: string): void
    }
    export interface B extends Omit<A, "visit"> { visit: (event: number) => void }
    export function install(a: A): void
    export function pick(n: string): A
    export function pick(n: number): B
  `);
  const { A, B, Event, install, pick } = models;
  assert.deepEqual(install.parameters, [{ type: A.type }]);
  assert.deepEqual({ ...types[A.type].parameters }, {
    handle: [{ type: "?" }, { type: Event.type }, { type: "string[]", nullable: true }],
    visit: [{ type: Event.type }],
  });
  assert.deepEqual(pick.overloads.map(s => s.result), [A.type, B.type]);
});

// +case=Optional callback inputs distinguish otherwise identical return models.
// +link=component://docs/frontend/typescript.md#声明环境
test("keep optional callback signatures separate from optional data", t => {
  const { modules: { models }, types } = compileModels(t, `
    export interface A { notify?: (message: string) => void; done?: () => void }
    export interface B { notify?: (message: number) => void; done?: () => void }
    export function choose(x: number): A
    export function choose(x: string): B
  `);
  const { A, B, choose } = models;
  assert.deepEqual({ ...types[A.type].parameters }, { notify: [{ type: "string" }], done: [] });
  assert.equal(types[A.type].methods.notify, undefined);
  assert.equal(types[A.type].optionalProperties.notify, "?");
  assert.deepEqual(choose.overloads.map(s => s.result), [A.type, B.type]);
});

// +case=An array or Promise does not hide a reachable callback input.
// A new object beyond the member limit stays opaque inside its container.
// +link=component://docs/frontend/typescript.md#声明环境
test("count member traversal independently from a single container", t => {
  const { modules: { models }, types } = compileModels(t, `
    export { Root }
    interface Root { group: Group }
    interface Group { run(items: Item[]): Promise<Answer> }
    interface Item { names: string[]; roots: Root[]; details: Deep[]; data: Deep }
    interface Answer { value: number; next: Promise<Root> }
    interface Deep { key: string }
  `);
  assert.deepEqual(Object.keys(models), ["Root"]);
  const root = models.Root.type;
  const group = types[types[root].properties.group];
  const items = group.parameters.run[0].type;
  assert.match(items, /^t\d+\[\]$/);
  assert.deepEqual({ ...types[items.slice(0, -2)].properties }, {
    names: "string[]", roots: root + "[]", details: "?[]", data: "?",
  });
  const answer = group.methods.run.match(/^Promise<(t\d+)>$/);
  assert.ok(answer);
  assert.deepEqual({ ...types[answer[1]].properties }, { value: "number", next: "Promise<" + root + ">" });
});

// +case=Many instantiations of a single declaration cannot consume another
// declaration's budget, hide exports or invalidate previously admitted IDs.
// +link=component://docs/frontend/typescript.md#声明环境
test("bound generic fanout per declaration and warn only on the CLI", t => {
  const write = workspace(t);
  const indices = Array.from({ length: 258 }, (_, i) => i);
  const file = write("wide.d.ts", `
    type Box<T> = { value: T }
    interface Root<T> { item: T }
    interface Other<T> { label: T }
    interface Wide {
      ${indices.map(i => `p${i}: Box<${i}>`).join("\n")}
      again: Box<0>
      tail: Root<257>
      other: Other<string>
    }
    ${indices.map(i => `declare const r${i}: Root<${i}>`).join("\n")}
    export { Wide, ${indices.map(i => "r" + i).join(",")} }
  `);
  const entries = ["wide=" + file];
  const summary = declarations(entries);
  const { types, modules: { wide } } = summary;
  const fields = types[wide.Wide.type].properties;
  const admitted = indices.slice(0, 256).map(i => fields["p" + i]);
  assert.equal(new Set(admitted).size, 256);
  assert.ok(admitted.every(id => types[id]));
  assert.equal(fields.p256, "?");
  assert.equal(fields.p257, "?");
  assert.equal(fields.again, fields.p0);
  assert.equal(fields.tail, wide.r257.value);
  assert.equal(types[fields.tail].properties.item, "number");
  assert.equal(types[fields.other].properties.label, "string");
  assert.deepEqual(declarations(entries), summary);

  const cli = fileURLToPath(new URL("./declarations.mjs", import.meta.url));
  const run = spawnSync(process.execPath, [cli, ...entries], { encoding: "utf8" });
  assert.equal(run.status, 0, run.stderr);
  assert.equal(run.stdout, JSON.stringify(summary) + "\n");
  assert.match(run.stderr, /2 .*references.*256/);
  const small = write("small.d.ts", "export const ready: boolean");
  const quiet = spawnSync(process.execPath, [cli, "small=" + small], { encoding: "utf8" });
  assert.equal(quiet.status, 0, quiet.stderr);
  assert.equal(quiet.stderr, "");
});

// +case=Only resolved alternatives with the same usable type may feed
// the next operation. A nullish branch belongs to the whole value.
// +link=component://docs/frontend/typescript.md#声明环境
test("preserve shared declaration alternatives without choosing a branch", t => {
  const { modules: { models }, types } = compileModels(t, `
    export interface Row { key: string }
    export type Result<T> = T extends "on" ? Row : undefined
    export interface Reader<T> {
      current: Result<T>
      next: T extends true ? null : Row
      tag: T extends true ? "ok" : "skip"
      conflict: T extends true ? Row : string
      opaque: T extends true ? any : Row
      missing: T extends true ? Missing : Row
      unresolved: T extends true ? T : null
      list: Row[] | undefined
      items: (Row | null)[]
      later: Promise<Row | undefined>
      label: "red" | "green" | null
      count: 1 | 2
      mixed: number | string
      read(): Row | null
    }
    export function load<T>(value: T): Result<T>
    export function choose(value: number): Row
    export function choose(value: string): Row | null
  `);
  const { Row, Reader, choose, load } = models;
  const nullable = "Nullable<" + Row.type + ">";
  const reader = types[Reader.type];
  assert.deepEqual({ ...reader.properties }, {
    current: nullable, next: nullable, tag: "string", conflict: "?", opaque: "?",
    missing: "?", unresolved: "?", list: "Nullable<" + Row.type + "[]>",
    items: "?[]", later: "Promise<?>", label: "Nullable<string>", count: "number", mixed: "?",
  });
  assert.equal(reader.methods.read, nullable);
  assert.equal(load.call, nullable);
  assert.deepEqual(choose.overloads.map(s => s.result), [Row.type, nullable]);
});


// +case=The common surface does not expose branch-only members. A
// discriminant retains its value only on the constituent that declares it.
// +link=component://docs/frontend/typescript.md#声明环境
test("preserve declared object unions and intersections", t => {
  const { modules: { models }, types } = compileModels(t, `
    export interface Open {
      kind: "open"; ready: true; label?: string; path: string
      next: State; clone(): this
    }
    export interface Closed {
      kind: "closed"; ready: false; label: string; code: number
      next: State; clone(): number
    }
    export type State = Open | Closed
    export type Named = Open & { name: string }
    export function current(): State | null
    export function list(): State[]
    export type PartialState<T> = Open | T
    export type Extended<T> = Open & T
    export type Mixed = Open | Date
    export type Empty = { a: string } | { b: string }
  `);
  const { Open, Closed, State, Named } = models;
  const state = types[State.type];
  assert.deepEqual(new Set(state.variants), new Set([Open.type, Closed.type]));
  assert.deepEqual({ ...state.properties }, { kind: "string", ready: "boolean", next: State.type });
  assert.deepEqual({ ...state.optionalProperties }, { label: "string" });
  assert.equal(state.literals, undefined);
  assert.equal(state.methods.clone, "?");
  assert.deepEqual({ ...types[Open.type].literals }, { kind: "open", ready: "true" });
  assert.deepEqual({ ...types[Closed.type].literals }, { kind: "closed", ready: "false" });
  assert.equal(types[Named.type].properties.name, "string");
  assert.equal(types[Named.type].properties.path, "string");
  assert.equal(models.current.call, "Nullable<" + State.type + ">");
  assert.equal(models.list.call, State.type + "[]");
  for (const name of ["PartialState", "Extended", "Mixed", "Empty"]) assert.equal(models[name].type, "?");
});

// +case=An indexed factory retains only the exact selected signature.
// +link=component://docs/frontend/typescript.md#声明环境
test("indexed result parameters preserve checker identity", t => {
  const dir = mkdtempSync(join(tmpdir(), "declarations-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const entry = join(dir, "events.d.ts");
  writeFileSync(entry, `interface Channel<F> {
    handle(fn: F): this
    label(name: string): this
    other(fn: (x: number) => void): void
  }
  export function select<T, K extends keyof T>(owner: T, key: K): Channel<T[K]>
  export function listen<T, K extends keyof T>(owner: T, key: K): Channel<Extract<T[K], (...xs: any[]) => any>>
  export function narrow<T, K extends keyof T>(owner: T, key: K): Channel<Extract<T[K], () => string>>
  export function swapped<T, K extends keyof T>(key: K, owner: T): Channel<T[K]>
  export function overloaded<T, K extends keyof T>(owner: T, key: K): Channel<T[K]>
  export function overloaded(owner: string, key: string): Channel<string>`);
  const { modules, types } = declarations(["events=" + entry]);
  for (const name of ["select", "listen"]) {
    assert.equal(modules.events[name].indexedResult, true);
    const shape = types[modules.events[name].call];
    assert.deepEqual(shape.parameters.handle, [{ type: "?", receiverArgument: true }]);
    assert.deepEqual(shape.parameters.label, [{ type: "string" }]);
    assert.equal(shape.parameters.other, undefined);
  }
  for (const name of ["narrow", "swapped", "overloaded"]) {
    assert.equal(modules.events[name].indexedResult, undefined);
  }
});

// +case=Projection follows the checker parameter identity on the receiver.
// +link=component://docs/frontend/typescript.md#声明环境
test("receiver results distinguish instantiations, overloads and local parameters", t => {
  const dir = mkdtempSync(join(tmpdir(), "declarations-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const entry = join(dir, "library.d.ts");
  writeFileSync(entry, `export interface Pair<A, B> {
    item: B; first?: A; values: B[]; nested: (A | null)[];
    read<U>(): B | undefined; load(): Promise<A>; shadow<B>(): B;
    choose(x: number): A; choose(x: string): B;
    mixed: string | B; fixed: string;
  }
  export class Box<T> { get(): T; value: T }
  export type View<T> = { row: T };
  export type Flip<T, U> = Pair<U,T>;
  export const closed: Pair<string,number>;`);
  const { modules, types } = declarations(["lib=" + entry]);
  const { Pair, Box, View, closed } = modules.lib;
  const pair = types[Pair.type];
  assert.deepEqual({ ...pair.receiverResults }, {
    item: { typeParameter: 2 }, first: { typeParameter: 1, nullable: true },
    values: { typeParameter: 2 }, read: { typeParameter: 2, nullable: true },
    load: { typeParameter: 1 },
  });
  assert.equal(pair.properties.values, "?[]");
  assert.equal(pair.methods.load, "Promise<?>");
  assert.equal(pair.methods.read, "?");
  assert.equal(types[closed.value].receiverResults, undefined);
  assert.equal(types[closed.value].properties.item, "number");
  assert.equal(types[Box.construct].receiverResults.get.typeParameter, 1);
  assert.equal(types[View.type].receiverResults.row.typeParameter, 1);
  assert.equal(types[modules.lib.Flip.type].receiverResults.item.typeParameter, 1);
});

// +case=Select the library by symbol, with no partial applications, even
// when the other slot is a known type or a local type has the same name.
// +link=component://docs/frontend/typescript.md#声明环境
test("retain concrete standard collection arguments in declarations", t => {
  const { modules, types } = compileModels(t, `
    export interface Row { key: string }
    type Index<T> = ReadonlyMap<string, T>
    export interface Result<T> {
      rows: Map<string, Row>; ids: Set<number>; byKey: Index<Row> | null;
      sets: ReadonlySet<Row>[]; fetch(): Promise<Map<string, Row>>;
      unknown: Map<any, Row>; missing: Set<Missing>; generic: Map<string, T>;
      nested: Map<string, Set<Row>>; nullable: Set<Row | null>; mixed: Map<number, string[]>;
    }
    export namespace Local {
      interface Map<K, V> { data: V }
      const own: Map<string, Row>
    }
    export function choose(): Map<Row, { a: string }>
    export function choose(): Map<Row, { a: number }>
    export function same(): Map<Row, { a: string }>
    export function same(): Map<Row, { a: string }>
  `);
  const { Row, Result, Local, choose, same } = modules.models;
  const id = Row.type, model = types[Result.type];
  assert.deepEqual({ ...model.properties }, {
    rows: `Map<string,${id}>`, ids: "Set<number>", byKey: `Nullable<ReadonlyMap<string,${id}>>`,
    sets: `ReadonlySet<${id}>[]`, unknown: "?", missing: "?", generic: "?", nested: "?", nullable: "?", mixed: "?",
  });
  assert.equal(model.receiverResults, undefined);
  assert.equal(model.methods.fetch, `Promise<Map<string,${id}>>`);
  assert.equal(types[types[Local.value].properties.own].properties.data, id);
  assert.notEqual(choose.overloads[0].result, choose.overloads[1].result);
  assert.equal(same.overloads[0].result, same.overloads[1].result);
});

test("an augmented standard symbol cannot supply collection slots", t => {
  const { modules } = compileModels(t, `
    declare global { interface Set<T> { extra: T } }
    export const rows: Set<string>
  `);
  assert.equal(modules.models.rows.value, "?");
});

// +case=Neither argument of an opaque application can displace a later
// valid member. A previously admitted type keeps its identity and budget.
// +link=component://docs/frontend/typescript.md#声明环境
test("discard newly admitted arguments of unknown collections", t => {
  const indices = Array.from({ length: 256 }, (_, i) => i);
  const { modules, types } = compileModels(t, `
    interface Box<T> { key: T }
    export interface Settings {
      known: Box<boolean>
      reused: Map<Box<boolean>, unknown>
      ${indices.map(i => `left${i}: Map<Box<${i}>, unknown>; right${i}: Map<any, Box<${i}>>`).join("\n")}
      useful: Box<string>
      again: Box<boolean>
    }
  `);
  const fields = types[modules.models.Settings.type].properties;
  assert.equal(fields.known, fields.again);
  assert.equal(fields.reused, "?");
  assert.equal(fields.left0, "?");
  assert.equal(fields.right255, "?");
  assert.equal(types[fields.useful].properties.key, "string");
  assert.deepEqual(new Set(Object.keys(types)), new Set([
    modules.models.Box.type, modules.models.Settings.type, fields.known, fields.useful,
  ]));
});
