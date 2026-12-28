export interface Row {
  id: string;
}

export interface Entry {
  row: Row;
}

export type Result = Entry & ({ kind: "ok"; detail: string } | { kind: "empty"; detail?: string });

export interface Failure {
  kind: "failed";
  reason: string;
}

export interface Response {
  outcome: Failure | { kind: "skipped"; reason: string };
}
