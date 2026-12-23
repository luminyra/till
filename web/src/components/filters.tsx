import { DatePicker } from "@luminyra/console/date-picker";
import type { Option } from "@luminyra/console/select-dropdown";
import { SelectDropdown } from "@luminyra/console/select-dropdown";
import { Button } from "@luminyra/console/ui/button";
import { Input } from "@luminyra/console/ui/input";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@luminyra/console/ui/input-group";
import { cn } from "cn";
import { Search, SlidersHorizontal, X } from "lucide-react";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

// Filters is the row over a list that narrows it. The filters are in the
// page's address, so a list can be linked to and survives a reload. On a
// phone only the search shows, and the others once asked for.
export function Filters({ search, children, active, onClear }: { search?: ReactNode; children: ReactNode; active: boolean; onClear: () => void }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  return (
    <div role="search" className="flex flex-wrap items-end gap-3 border-b px-4 py-4 sm:px-5">
      {search}
      <Button variant="outline" aria-expanded={open} className="sm:hidden" onClick={() => setOpen(!open)}>
        <SlidersHorizontal data-icon="inline-start" />
        {t("filters.more")}
      </Button>
      <div className={cn("contents", !open && "max-sm:hidden")}>{children}</div>
      {active && (
        <Button variant="ghost" onClick={onClear}>
          <X data-icon="inline-start" />
          {t("filters.clear")}
        </Button>
      )}
    </div>
  );
}

const anyValue = "any";

function Labelled({ id, label, className, children }: { id: string; label: string; className?: string; children: ReactNode }) {
  return (
    <div className={cn("flex min-w-0 flex-col gap-1.5 max-sm:min-w-[calc(50%-0.375rem)] max-sm:flex-1", className)}>
      <label htmlFor={id} className="text-xs font-medium text-muted-foreground">
        {label}
      </label>
      {children}
    </div>
  );
}

// PickFilter narrows a list to one of a few values, or none.
export function PickFilter({ label, value, items, onChange }: { label: string; value: string | undefined; items: Option[]; onChange: (value: string | undefined) => void }) {
  const { t } = useTranslation();
  const id = useId();
  return (
    <Labelled id={id} label={label}>
      <SelectDropdown id={id} className="sm:w-40" value={value ?? anyValue} items={[{ value: anyValue, label: t("filters.any") }, ...items]} onChange={(v) => onChange(v === anyValue ? undefined : v)} />
    </Labelled>
  );
}

// TextFilter narrows a list to what is typed, once the typing pauses.
export function TextFilter({ label, value, placeholder, onChange, search, className }: { label: string; value: string | undefined; placeholder?: string; onChange: (value: string | undefined) => void; search?: boolean; className?: string }) {
  const id = useId();
  const [text, setText] = useState(value ?? "");
  const typed = useRef(value ?? "");
  // The address changed by itself, as by Back or by clearing the filters.
  useEffect(() => {
    if ((value ?? "") !== typed.current) {
      typed.current = value ?? "";
      setText(value ?? "");
    }
  }, [value]);
  const commit = (v: string) => {
    if (v.trim() === typed.current) return;
    typed.current = v.trim();
    onChange(typed.current || undefined);
  };
  const latest = useRef(commit);
  latest.current = commit;
  useEffect(() => {
    const timer = setTimeout(() => latest.current(text), 400);
    return () => clearTimeout(timer);
  }, [text]);
  const props = { id, value: text, placeholder, maxLength: 256, spellCheck: false, autoComplete: "off", onChange: (e: React.ChangeEvent<HTMLInputElement>) => setText(e.target.value), onKeyDown: (e: React.KeyboardEvent) => e.key === "Enter" && commit(text) };
  return (
    <Labelled id={id} label={label} className={cn(search && "max-sm:min-w-full sm:w-80", className)}>
      {search ? (
        <InputGroup>
          <InputGroupAddon>
            <Search />
          </InputGroupAddon>
          <InputGroupInput {...props} />
        </InputGroup>
      ) : (
        <Input {...props} className="sm:w-44" />
      )}
    </Labelled>
  );
}

// DayFilter narrows a list to a day on, or up to one.
export function DayFilter({ label, value, min, max, onChange }: { label: string; value: string | undefined; min?: string; max?: string; onChange: (value: string | undefined) => void }) {
  const { t } = useTranslation();
  const id = useId();
  return (
    <Labelled id={id} label={label}>
      <DatePicker id={id} className="sm:w-48" value={value ?? ""} min={min} max={max} clearable placeholder={t("filters.any")} onChange={(day) => onChange(day || undefined)} />
    </Labelled>
  );
}
