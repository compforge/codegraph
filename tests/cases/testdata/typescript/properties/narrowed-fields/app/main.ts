import type { Entry } from "../model/types"

export function revise(entries: Entry[], retry: boolean) {
  let entry = entries[0]
  if (retry) entry = entries[1]
  if (entry.kind === "draft") {
    entry.text += "!"
    entry.marked = true
  }
}

export function title(entry: Entry | undefined) {
  if (entry?.["kind"] !== "published" && entry?.marked) return "draft"
  if (entry?.kind === "published") return entry.title
}

class View<T> {
  constructor(render: (value: T) => string) {}
}

export class Preview extends View<Entry> {
  constructor() {
    super(entry => entry.kind === "published" ? entry.title : "")
  }
}
