import { Check, Pipette } from "lucide-react";
import { useRef } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";

import { useTheme } from "@/context/theme-provider";
import { type Accent, accents } from "@/lib/accent";

// AccentPicker picks the theme color: a swatch per preset, and a last one
// that opens the system's color picker for a color of one's own.
export function AccentPicker({ size = "md", className }: { size?: "sm" | "md"; className?: string }) {
  const { t } = useTranslation();
  const { accent, setAccent, custom, setCustom } = useTheme();
  const input = useRef<HTMLInputElement>(null);
  const dot = size === "sm" ? "size-6" : "size-8";
  const pick = (a: Accent, e: React.MouseEvent) => {
    if (a === "custom") {
      input.current?.click();
      return;
    }
    setAccent(a, { x: e.clientX, y: e.clientY });
  };
  return (
    <div role="radiogroup" aria-label={t("accent.label")} className={cn("flex flex-wrap items-center gap-2", className)}>
      {accents.map((a) => {
        const on = a === accent;
        return (
          <button
            key={a}
            type="button"
            role="radio"
            aria-checked={on}
            aria-label={t(`accent.names.${a}`)}
            title={t(`accent.names.${a}`)}
            data-swatch={a}
            onClick={(e) => pick(a, e)}
            className={cn(
              "relative grid shrink-0 place-items-center rounded-full bg-(--accent-fill) text-white shadow-soft ring-1 ring-black/5 ring-inset ring-offset-2 ring-offset-popover transition-[transform,box-shadow] duration-300 ease-spring outline-none hover:scale-110 focus-visible:ring-2 focus-visible:ring-ring active:scale-95",
              dot,
              on && "scale-110 shadow-[0_0_0_2px_var(--popover),0_0_0_4px_var(--foreground)]",
            )}
          >
            {a === "custom" && !on && <Pipette className="size-3.5 drop-shadow" />}
            {on && <Check className="size-3.5 [color:var(--accent-on,#1d2939)] drop-shadow-sm" strokeWidth={3} />}
          </button>
        );
      })}
      <input ref={input} type="color" className="sr-only" tabIndex={-1} aria-hidden="true" value={custom} onChange={(e) => setCustom(e.target.value)} />
    </div>
  );
}
