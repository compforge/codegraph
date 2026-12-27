import type { Entry, Result } from "../model/entry";

export function readers(input: Entry) {
  let current: Entry | undefined;
  function peek() {
    return current?.row;
  }
  current = input;
  return peek;
}

export function selected(input: Result) {
  let current: Result | null;
  function clear() {
    current = null;
  }
  current = input;
  return { id: current.row.id, clear };
}
