export interface Done {
  output: string;
}

export interface Failed {
  output?: string;
  reason?: string;
}
