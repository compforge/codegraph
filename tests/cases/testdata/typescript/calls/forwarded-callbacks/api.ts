type Callback = () => void

export function forward(first: Callback, second: Callback) {
    invoke(second)
}

function invoke(cb: Callback) {
    cb()
}

export function uncertain(cb?: Callback) {
    cb?.()
}
