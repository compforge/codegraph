import "./init"
import { save as store } from "./storage"
import { send } from "./network"

export function create() {
    store()
}

export function notify() {
    send()
}
