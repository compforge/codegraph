export function invoke(fn: () => void) {
    fn()
}

function save() {}
invoke(save)

export function open(cb: () => void) {
    cb()
}
