export interface Options {
  label?: string
  notify?: () => void
}

export type Job = Options & { id: number }
export type Task = Options & { key: string }
export type Other = { label?: string }
