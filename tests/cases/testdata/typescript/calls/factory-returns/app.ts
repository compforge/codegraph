function load() {}
function save() {}

function direct() {
    return save
}

function choose(flag: boolean) {
    if (flag) return load
    return save
}

function partial(flag: boolean) {
    if (flag) return save
}

function recursive(flag: boolean): () => void {
    if (flag) return load
    return recursive(true)
}

export function run(flag: boolean) {
    const first = direct()
    first()
    const both = choose(flag)
    both()
    const maybe = partial(flag)
    maybe?.()
    const cycle = recursive(flag)
    cycle()
}
