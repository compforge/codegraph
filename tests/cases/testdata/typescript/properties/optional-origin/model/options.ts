export interface Options {
  label?: string
  size: number
  notify?: () => void
  start?(id: number): void
}

export type Job = Options & { id: number }
export type Task = Options & { key: string }
export type Other = { label?: string }
