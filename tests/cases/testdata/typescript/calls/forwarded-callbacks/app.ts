import { forward, uncertain } from "./api"

function skip() {}
function load() {}
function save() {}

export function read() {
    forward(skip, load)
    uncertain(load)
}

export function write() {
    forward(skip, save)
    uncertain()
}
