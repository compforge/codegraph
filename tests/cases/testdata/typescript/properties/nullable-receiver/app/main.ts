import type { Ticket } from "../model/ticket"

export function describe(ticket: Ticket | null | undefined) {
  if (!ticket?.seat) return
  return ticket.zone
}

export function assigned(ticket?: Ticket) {
  if (ticket?.seat) return ticket["seat"]
}

export function lookup(ticket?: Ticket) {
  if (ticket?.seat === undefined) return ticket.zone
}
