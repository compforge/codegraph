function value() { return 1 }
const fn = value

function consume(n: number) { return n }

export function run() {
    return consume(fn())
}
