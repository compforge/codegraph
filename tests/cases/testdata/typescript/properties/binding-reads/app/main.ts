import type { Job } from "../model/job"

export function describe({ title: label, rank = 0 }: Job) {
  return label + rank
}

export function names(jobs: Job[]) {
  return jobs.map(({ owner: { name } }) => name)
}

export function first(jobs: Job[]) {
  for (const { title } of jobs) return title
}

export function unknown({ title }: any) {
  return title
}
