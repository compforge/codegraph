import type { Item } from "./model";

export function create() {
  function find(): Item | undefined;
  function find(id: string): Item | undefined;
  function find(id?: string): Item | undefined { return undefined; }
  return find;
}

export declare function load(): Item;
