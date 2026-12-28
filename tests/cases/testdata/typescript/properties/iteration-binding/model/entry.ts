export interface Item {
  id: string;
  label?: string;
}

export interface Local extends Item {
  kind: "file";
  source?: never;
}

export interface Remote extends Item {
  kind: "file";
  source: { key: string };
}

export interface Folder extends Item {
  kind: "folder";
}

export type Entry = Local | Remote | Folder;
