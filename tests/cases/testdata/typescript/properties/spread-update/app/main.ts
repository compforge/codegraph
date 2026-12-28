import type { Entry } from "../model/entry";

export function list(input: Entry | undefined, selected?: string[]) {
  let entry = input;
  if (!entry) return;
  if (selected) entry = { ...entry, labels: selected };
  return entry.labels;
}
