interface Job { id: string }

export type ManagedJob = Job & { close(): void }
export type OtherJob = { close(): void }
export type Overloaded = { close(): void; close(force: boolean): void }
