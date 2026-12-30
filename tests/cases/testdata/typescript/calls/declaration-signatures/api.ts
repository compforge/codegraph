export class Row {
    save() {}
}

export class Draft {
    save() {}
}

export function keep<T extends Row>(item: T): T {
    item.save()
    return item
}

export function handle<T extends Row>(item: T) {}

export function visit(fn: typeof handle) {}
