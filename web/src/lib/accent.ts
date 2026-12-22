// The console's theme colors: blue, as in ward's console, presets of styles.css, and a
// custom color.
export const accents = ["blue", "butter", "violet", "teal", "emerald", "orange", "pink", "graphite", "custom"] as const;
export type Accent = (typeof accents)[number];

export const defaultAccent: Accent = "blue";

function known(name: string | null): name is Accent {
  return (accents as readonly string[]).includes(name ?? "");
}

// readAccent is the theme color a browser keeps, or the default.
export function readAccent(picked: string | null): Accent {
  return known(picked) ? picked : defaultAccent;
}
