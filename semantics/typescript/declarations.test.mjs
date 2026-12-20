import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { declarations } from "./declarations.mjs";

// +case=Only unanimous overloads provide results. Type-only re-exports
// preserve their type without providing a constructor.
// +link=component://docs/languages.md#声明环境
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
