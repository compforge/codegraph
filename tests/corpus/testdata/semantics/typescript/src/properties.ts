export interface Entry { title: string }
export interface Catalog { entries: Entry[] }
export function title(catalog: Catalog) {
  const local = catalog.entries[0];
  return local.title;
}

export async function titles(input: Promise<Catalog>) {
  const catalog = await input;
  return catalog.entries.filter(e => e.title.length > 0).map(e => e.title);
}

type Entries = ReadonlyArray<Entry>;
export function labels(input: { items: Entries }) {
  const names: string[] = [];
  for (const entry of input.items) names.push(entry.title);
  const [first] = input.items;
  return first.title;
}
