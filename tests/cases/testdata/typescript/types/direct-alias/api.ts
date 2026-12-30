import type { Entry as Imported, Box } from "./model"
import type * as model from "./model"

export type Item = Imported
export type Record = (Item)
export type Qualified = model.Entry
export type Choice = Item | Record
export type Wrapped = Box<Item>
interface T { other: string }
export type Identity<T> = T

export function read(record: Record) {
    return record.id
}
