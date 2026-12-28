import type { catalog } from "../model/catalog";

export type Content = Awaited<ReturnType<typeof catalog.files.reader.open>>;
