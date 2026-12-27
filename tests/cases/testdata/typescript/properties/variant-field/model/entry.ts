export interface Detail {
  kind: "detail";
  note?: string;
  author?: string;
}

export interface Empty {
  kind: "empty";
}

export type Entry = Detail | Empty;
