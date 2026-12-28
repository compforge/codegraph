import type { Message, Packet } from "../model/packet";

export async function preview(load: () => Promise<Packet>) {
  const packet = await load();
  const copy = { ...packet, seen: true };
  return copy.message?.text;
}

export function fill(packet: Packet, fallback: Message | undefined) {
  if (!packet.message) packet.message = fallback;
  if (packet.message) return packet.message.text;
}
