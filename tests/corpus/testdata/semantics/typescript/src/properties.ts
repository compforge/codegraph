export interface Entry { title: string }
export interface Catalog { entries: Entry[] }
export function title(catalog: Catalog) {
  const local = catalog.entries[0];
  return local.title;
}
