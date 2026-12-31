import "./init"
import * as store from "./store"

export function run() {
    store.save()
}

export function shadow() {
    const store = { save() {} }
    store.save()
}
