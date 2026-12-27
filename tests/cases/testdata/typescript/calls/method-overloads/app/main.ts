import { Context, Store } from "../api/store"

export function save(store: Store, context: Context) {
  store.add("one").inspect()
  context.store.add(["two", "three"]).flush()
}
