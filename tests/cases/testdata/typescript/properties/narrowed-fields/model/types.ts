export interface Draft {
  kind: "draft"
  text: string
  marked?: boolean
}

export interface Published {
  kind: "published"
  title: string
}

export type Entry = Draft | Published
