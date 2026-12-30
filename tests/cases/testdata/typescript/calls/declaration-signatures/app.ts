import { Draft, Row, keep, visit } from "./api"

export function run(row: Row, draft: Draft) {
    keep(row).save()
    keep(draft).save()
    visit(item => item.save())
}
