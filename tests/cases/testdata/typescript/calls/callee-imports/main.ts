import "./init"
import { save as store, update } from "./storage"
import { send } from "./network"

export function create() {
    store()
    update()
}

export function notify() {
    send()
}
