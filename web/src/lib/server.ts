// serverURL resolves the server config.json names against the console's
// own URL, as a base that the API's relative paths extend.
export function serverURL(server: string, base: string): URL {
  const u = new URL(server, base);
  if (!u.pathname.endsWith("/")) u.pathname += "/";
  return u;
}
