import path from "node:path";

import { mergeConfig } from "vite";

import base from "../vite.config.ts";
import { mock } from "./mock.ts";

// The console on made-up data, for looking at it: pnpm look
const root = path.join(import.meta.dirname, "..");

// The policy that deploy/nginx.conf.template serves, less ward's and till's
// origins, which here are the console's own.
const csp = "default-src 'self'; img-src 'self' data: https://images.luminyra.dev; style-src 'self'; script-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'";

export default mergeConfig(base, {
  root,
  plugins: [mock()],
  server: { host: "127.0.0.1", proxy: {} },
  preview: { host: "127.0.0.1", headers: { "Content-Security-Policy": csp } },
});
