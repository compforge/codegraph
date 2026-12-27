export interface Book {
  page: Page;
}

export type Page = { title: string } & (
  | { picture: Picture; text?: never }
  | { picture?: never; text: TextBlock }
);

export interface Picture { url: string }
export interface TextBlock { body: string }
