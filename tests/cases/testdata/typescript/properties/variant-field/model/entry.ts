export interface Detail {
  kind: "detail";
  note?: string;
}

export interface Empty {
  kind: "empty";
}

export type Entry = Detail | Empty;
