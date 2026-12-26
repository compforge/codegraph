export interface Owner {
  name: string
}

export interface Job {
  title: string
  owner: Owner
  rank?: number
}
