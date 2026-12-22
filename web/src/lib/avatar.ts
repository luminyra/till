// initials are the one or two letters that stand for a name: the first
// letters of its first two words, or its first letter.
export function initials(name: string): string {
  const words = name.trim().split(/[\s._-]+/).filter(Boolean);
  const letters = words.length > 1 ? words[0][0] + words[1][0] : (words[0] ?? "?").slice(0, 1);
  return letters.toUpperCase();
}

// Tints that tell people and apps apart; their letters do too.
const tints = [
  "bg-[light-dark(#e9f0ff,#1b2a4d)] text-[light-dark(#1f54de,#8fb4ff)]",
  "bg-[light-dark(#e1efec,#183a3a)] text-[light-dark(#0e6f68,#4dbfb0)]",
  "bg-[light-dark(#f3effe,#271f45)] text-[light-dark(#6d28d9,#c4b5fd)]",
  "bg-[light-dark(#fff2e8,#3a2416)] text-[light-dark(#b93f0b,#fdba74)]",
  "bg-[light-dark(#fdeef6,#3a1830)] text-[light-dark(#be185d,#f9a8d4)]",
];

// The same hues, full, with white letters on them: for where there is room.
const inks = ["bg-[#2558e8]", "bg-[#0e7a72]", "bg-[#7040d8]", "bg-[#c2470f]", "bg-[#c0266b]"];

function pick(of: string[], key: string): string {
  const n = [...key].reduce((sum, c) => sum + c.charCodeAt(0), 0);
  return of[n % of.length];
}

// tintOf is the tint of whatever the key names, always the same one, and
// inkOf the full color of the same hue.
export const tintOf = (key: string) => pick(tints, key);
export const inkOf = (key: string) => pick(inks, key);
