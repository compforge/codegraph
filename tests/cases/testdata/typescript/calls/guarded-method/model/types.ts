export interface Connection {
  close(): void;
}

export declare function connect(): Promise<Connection | undefined>;
