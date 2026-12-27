import type { Job, JobSpec, Result } from "../model/job";

export function execute<T>(job: Job<T>) {
  return [job.name, job.run()];
}

export function renderer<T>(job: Job<T>) {
  return job.render;
}

export function unchecked<T>(job: Job<T>, value: T) {
  // @ts-expect-error The method may be absent.
  return job.render(value);
}

export function describe<T>(result: Result<T>) {
  return result.summary ?? result.id;
}

export function selected<T, K extends keyof JobSpec<T>>(job: Pick<JobSpec<T>, K>) {
  // @ts-expect-error The selected keys need not include name.
  return job.name;
}

export function excluded<T>(job: Job<T>) {
  // @ts-expect-error The public job excludes prepare.
  return job.prepare();
}
