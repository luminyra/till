import { useNavigate } from "@tanstack/react-router";

type Search = Record<string, string | undefined>;

// useFilters reads and writes the filters in the page's address. Setting
// one replaces the address rather than adding to the history, so that Back
// leaves the page. key names the filters picked, for a table to start over
// with when they change.
export function useFilters<S extends Search>(search: S) {
  const navigate = useNavigate();
  const go = (next: Search) => void navigate({ to: ".", search: next as never, replace: true });
  return {
    set: (name: keyof S & string) => (value: string | undefined) => go({ ...search, [name]: value }),
    clear: () => go({}),
    active: Object.values(search).some(Boolean),
    key: JSON.stringify(search),
  };
}
