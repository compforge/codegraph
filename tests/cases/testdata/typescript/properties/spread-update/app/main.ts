import type { Entry } from "../model/entry";

export function list(input: Entry | undefined, selected?: string[]) {
  let entry = input;
  if (!entry) return;
  if (selected) entry = { ...entry, labels: selected, note: "filtered" };
  return { labels: entry.labels, note: entry.note };
}

export function rename(input: Entry, name?: string) {
  let current = input;
  if (name) current = { labels: [name] };
  return current.labels;
}

export function initialize(input: Entry | undefined) {
  let entry = input;
  if (!input) {
    entry = { labels: ["new"] };
    return entry.labels;
  }
  return [];
}

export function reset(input: Entry | undefined) {
  let entry = input;
  if (!entry) entry = { labels: [] };
  entry.labels = ["reset"];
}
