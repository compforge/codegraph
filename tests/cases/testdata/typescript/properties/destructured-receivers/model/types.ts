export interface Hooks {
  notify?: (delay?: number) => void;
  delay?: number;
}

export interface Meter {
  add(value: number): void;
}

export interface Context {
  hooks?: Hooks;
  meter: Meter;
}
