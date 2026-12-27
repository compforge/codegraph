import type { Book } from "../model/page";

export function describe(book: Book) {
  const page = book.page;
  if (page.picture) return page.picture.url;
  const text = page.text;
  return () => text.body;
}
