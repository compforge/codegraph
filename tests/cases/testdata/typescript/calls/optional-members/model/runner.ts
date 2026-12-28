export interface Runner {
  setup?(): void
  notify?: () => void
}
