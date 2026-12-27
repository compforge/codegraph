import type { Entry } from "../model/entry";

export function notes(entries: readonly Entry[]) {
  return entries.flatMap(entry => {
    if (entry.kind !== "detail") return [];
    return entry["note"] ? [entry.note] : [];
  });
}
