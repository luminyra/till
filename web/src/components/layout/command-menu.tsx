import { CommandPalette, PaletteGroup, PaletteRow } from "@luminyra/console/command-palette";
import type { CommandMenuProps } from "@luminyra/console/shell";
import { useNavigate } from "@tanstack/react-router";
import { CreditCard, Repeat } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { nav } from "@/components/layout/nav";
import { useSession } from "@/context/session";
import { useHostSearch } from "@/hooks/use-app-of-page";

// CommandMenu jumps to any page, looks up a payment or a subscription by
// what till, the app or the provider calls it, and changes the console's
// preferences, from the keyboard.
export default function CommandMenu({ open, onOpenChange }: CommandMenuProps) {
  const { t } = useTranslation();
  const { signOut } = useSession();
  const navigate = useNavigate();
  const search = useHostSearch();
  const [query, setQuery] = useState("");
  const typed = query.trim();
  return (
    <CommandPalette open={open} onOpenChange={onOpenChange} query={query} onQueryChange={setQuery} onSignOut={signOut}>
      <PaletteGroup heading={t("finder.pages")}>
        {nav.flatMap((g) => g.items.map((item) => (
          <PaletteRow key={item.to} value={`page ${item.to}`} keywords={[t(`nav.pages.${item.label}`), item.label]} icon={item.icon} title={t(`nav.pages.${item.label}`)} opens={{ path: item.to, search: search(item.to) }} />
        )))}
      </PaletteGroup>

      {typed && (
        <PaletteGroup heading={t("finder.lookUp")}>
          <PaletteRow key={`payments ${typed}`} value={`look up payments ${typed}`} keywords={[typed]} icon={CreditCard} title={t("finder.payments", { query: typed })} sub={t("finder.paymentsHint")} runs={() => navigate({ to: "/payments", search: { q: typed, ...search("/payments") } })} />
          <PaletteRow key={`subscriptions ${typed}`} value={`look up subscriptions ${typed}`} keywords={[typed]} icon={Repeat} title={t("finder.subscriptions", { query: typed })} sub={t("finder.subscriptionsHint")} runs={() => navigate({ to: "/subscriptions", search: { q: typed, ...search("/subscriptions") } })} />
        </PaletteGroup>
      )}
    </CommandPalette>
  );
}
