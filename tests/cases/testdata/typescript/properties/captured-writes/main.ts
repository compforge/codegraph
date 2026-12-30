interface Ready { kind: "ready"; value: string }
interface Empty { kind: "empty" }
type Entry = Ready | Empty

export function independent(entry: Entry) {
  function clear(entry: Entry) {
    entry.kind = "empty"
  }
  if (entry.kind === "ready") return entry.value
}

export function captured(entry: Entry) {
  const alias = entry
  const copy = (alias)
  function clear() {
    copy.kind = "empty"
  }
  if (entry.kind === "ready") return entry.value
}

export function computed(entry: Entry, key: "kind") {
  function clear() {
    entry[key] = "empty"
  }
  if (entry.kind === "ready") return entry.value
}
