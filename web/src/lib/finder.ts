// match ranks a result for what was typed: every word typed must be in
// its title or keywords, a title that starts with the query first, then
// a word that does, then anywhere. cmdk's own match takes letters in
// order with gaps, which finds "openai" for "deep".
export function match(_value: string, search: string, keywords?: string[]): number {
  const words = search.toLowerCase().trim().split(/\s+/).filter(Boolean);
  if (words.length === 0) return 1;
  const fields = (keywords ?? []).map((k) => k.toLowerCase());
  const hay = fields.join(" ");
  if (!words.every((w) => hay.includes(w))) return 0;
  const q = words.join(" ");
  const title = fields[0] ?? "";
  if (title === q) return 1;
  if (title.startsWith(q)) return 0.9;
  if (fields.some((f) => f.split(/[\s\-_/.·]+/).some((part) => part.startsWith(words[0])))) return 0.7;
  return 0.4;
}
