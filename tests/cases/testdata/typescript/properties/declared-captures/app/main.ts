import type { Entry, Response, Result } from "../model/entry";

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

export function message(input: Response) {
  let current: Response | undefined;
  function clear() {
    current = undefined;
  }
  current = input;
  const reason = current.outcome.kind === "failed" ? current.outcome.reason : "";
  return { reason, clear };
}
