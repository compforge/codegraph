import type { Row } from "../model/row";

export function labels(rows?: readonly Row[]) {
  return rows?.filter(row => row.active).map(row => row.label);
}

export function anyActive(rows?: Row[]) {
  return rows?.some(row => row.active);
}

export function first(rows?: Row[]) {
  return rows?.find(row => row.active);
}

export function allActive(rows?: readonly Row[]) {
  return rows?.every(row => row.active);
}

export function collect(rows?: readonly Row[]) {
  return rows?.flatMap(row => [row.label]);
}

export function visit(rows?: readonly Row[]) {
  rows?.forEach(row => { void row.label; });
}
