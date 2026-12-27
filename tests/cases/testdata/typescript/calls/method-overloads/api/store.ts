export class Store {
  add(item: string): Single
  add(items: readonly string[]): Batch
  add(input: string | readonly string[]): Single | Batch {
    return typeof input === "string" ? new Single() : new Batch()
  }
}

export class Single {
  inspect() {}
}

export class Batch {
  flush() {}
}

export class Context {
  readonly store = new Store()
}
