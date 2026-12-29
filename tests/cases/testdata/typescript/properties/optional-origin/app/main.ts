import type { Job, Task, Other } from "../model/options"

export function title(job: Job) {
  return job.label
}

export function shared(item: Job | Task) {
  return item["label"]
}

export function ambiguous(item: Job & Other) {
  return item.label
}

export function mapped(job: Partial<Job>) {
  return job.label
}

type Patch<T> = Readonly<Partial<Pick<T, keyof T>>>

export function patch(job: Patch<Job>) {
  return job["size"]
}

export function visible(job: Omit<Job, "id"> & { key: string }) {
  return job.label
}

export function overlap(job: Partial<Job & Other>) {
  return job.label
}

type Rename<T> = { [K in keyof T as `copy_${K & string}`]?: T[K] }

export function renamed(job: Rename<Job>) {
  return job.copy_label
}

export function change(job: Partial<Job>) {
  job.label = "ready"
  job.notify?.()
}

export function update(job: Job) {
  job.label = "done"
  job.notify?.()
}

export function bracket(job: Job) {
  job["label"] = "updated"
}

export function invalid(job: Job) {
  job.label = 42
}

export function frozen(job: Readonly<Partial<Job>>) {
  job.label = "new"
}

export function unchecked(job: Job, value: any) {
  job.label = value
}

export function replace(job: Job) {
  job.notify = () => {}
}

export function compound(job: Job) {
  job.label += "!"
}

export class Cache {
  #label?: string

  set() { this.#label = "ready" }
  get() { return this.#label }
  ensure() { return this.#label ??= "default" }
}

export function ensure(job: Job) {
  return job.label ??= "default"
}

export function incompatible(job: Job) {
  job.label ??= 42
}

export function patchSize(job: Partial<Job>) {
  job.size = 12
}

export function rejectSize(job: Partial<Job>) {
  job.size = "large"
}

export function rejectRename(job: Rename<Job>) {
  job.copy_label = "new"
}

export function rejectCallback(job: Job) {
  job.notify = (text: string) => {}
}

export function clear(job: Job) {
  job.notify = undefined
}

export function fallback(job: Job) {
  job.label ||= "default"
}

export function replaceExisting(job: Job) {
  job.label &&= "updated"
}

export function install(job: Job) {
  job.start = (id: number) => {}
}

export function incompatibleMethod(job: Job) {
  job.start = (id: string) => {}
}

export function readonlyMethod(job: Readonly<Job>) {
  job.start = () => {}
}
