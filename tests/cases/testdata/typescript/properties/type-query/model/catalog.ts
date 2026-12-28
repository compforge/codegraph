export interface Reader {
  open(name: string): Promise<string>;
}

export interface Files {
  reader: Reader;
}

export interface Catalog {
  files: Files;
}

export declare const catalog: Catalog;
