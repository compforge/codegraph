export interface JobSpec<T> {
  name: string;
  prepare(): void;
  run(): T;
  render?(value: T): string;
}

export type Job<T> = Omit<JobSpec<T>, "prepare">;

export interface Metadata {
  id: string;
  summary?: string;
}

export type Result<T> = Metadata & (
  | { ok: true; value: T }
  | { ok: false; error: string }
);
