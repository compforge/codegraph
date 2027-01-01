import type { Row } from "./data";

export function read(rows: Row[], replacement?: string) {
  const results = rows.map(row => {
    if (row.kind === "item" && replacement) {
      return { ...row, id: replacement };
    }
    return row;
  });
  const result = results[0];
  const isItem = result.kind === "item";
  if (isItem) return result.id;
}

export function replace(rows: Row[]) {
  const results = rows.map(row => {
    if (row.kind === "empty") return row;
    return { ...row, id: "new" };
  });
  const result = results[0];
  const isItem = result.kind === "item";
  if (isItem) return result.id;
}
