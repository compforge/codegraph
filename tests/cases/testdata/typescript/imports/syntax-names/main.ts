export const meta = "value";

export function inspect() {
  outer: for (const item of [meta]) {
    if (item) break outer;
    continue outer;
  }
  return [import.meta, new.target];
}
