import type { Entry } from "../model/entry";

export function notes(entries: readonly Entry[]) {
  return entries.flatMap(entry => {
    if (entry.kind !== "detail") return [];
    return entry["note"] ? [entry.note] : [];
  });
}

export function author(entry: Entry) {
  if (entry.kind !== "detail") return;
  if (entry.note) return entry.author;
}
