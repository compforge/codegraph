function start() {}

export async function run(key) {
  (await import("./jobs"))["start"]();
  (await import("./jobs"))[key]();
  start();
}
