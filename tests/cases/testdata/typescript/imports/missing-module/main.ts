import { save as store } from "./missing"

export function write() {
    store()
}

export function shadow() {
    function store() {}
    store()
}
