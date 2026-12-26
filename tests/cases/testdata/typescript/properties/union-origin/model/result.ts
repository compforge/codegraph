export interface Ready<T> {
  kind: "ready"
  value: T
}

export interface Pending<T> {
  kind: "pending"
  value?: T
}

export type Result<T> = { id: number } & (Ready<T> | Pending<T>)
