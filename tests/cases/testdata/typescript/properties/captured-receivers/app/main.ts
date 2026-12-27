import type { Entry, Row } from "../model/row";

export function labels(rows: readonly Row[], readers: Array<() => string>) {
  for (const row of rows) {
    readers.push(() => row.id);
  }
}

export function notes(entries: readonly Entry[], readers: Array<() => string | undefined>) {
  for (const { row } of entries) {
    readers.push(() => row.note);
  }
}

export function label({ row }: Entry) {
  return () => row.id;
}

export async function loadedId(input: Promise<Row | undefined>) {
  let row;
  try {
    row = await input;
  } catch {
    return;
  }
  if (!row) return;
  return () => row.id;
}

export function selectedNote(first: Row, second: Row, replace: boolean) {
  let current = first;
  if (replace) current = second;
  return current.note;
}
