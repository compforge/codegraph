import { connect } from "../model/types";

export async function run() {
  let connection;
  if (!(connection = await connect())) return;
  connection.close();
}
