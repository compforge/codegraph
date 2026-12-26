interface User { id: number }

function entry(raw: string, input: any) {
  JSON.parse(raw).name = input.label
  input.save()
  return (JSON.parse(raw) as User).id
}
