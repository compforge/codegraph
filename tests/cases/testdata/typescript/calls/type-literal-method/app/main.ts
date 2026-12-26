import type { ManagedJob, OtherJob, Overloaded } from "../api/job"

export function finish(job: ManagedJob, other: OtherJob) {
  job.close()
  other.close()
}

export function ambiguous(job: ManagedJob | OtherJob, overloaded: Overloaded) {
  job.close()
  overloaded.close()
}
