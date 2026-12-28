export async function status() {
  return (await import("../api/worker")).label;
}

export async function run() {
  return (await import("../api/worker")).start();
}
