interface User { id: number }

function entry(raw: string, input: any) {
  JSON.parse(raw).name = input.label
  input.save()
  return (JSON.parse(raw) as User).id
}

function decode(raw: string) { return JSON.parse(raw) }

function fields(raw: string) {
  const data = decode(raw)
  for (const row of data.rows) {
    row.save()
  }
  return data["title"]
}
