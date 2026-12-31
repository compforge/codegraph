import "./init"
import { save } from "./api"
import * as api from "./api"

export function run() {
    save()
}

export function submit() {
    api.save()
}

export function select() {
    return save
}

export function shadow() {
    function save() {}
    save()
}
