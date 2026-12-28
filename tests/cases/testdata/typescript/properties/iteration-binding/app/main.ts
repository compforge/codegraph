import type { Entry } from "../model/entry";

export function collect(items: readonly Entry[]) {
  const labels: string[] = [];
  for (const item of items) {
    if (item.kind !== "file") continue;
    const key = item.source?.key;
    labels.push(item.label ?? key ?? item.id);
  }
  return labels;
}
