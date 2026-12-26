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

export function update(job: Job) {
  job.label = "done"
  job.notify?.()
}
