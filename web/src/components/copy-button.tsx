import { Check, Copy } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";

// CopyButton copies a value; compact shows the icon alone.
export function CopyButton({ value, compact }: { value: string; compact?: boolean }) {
  const { t } = useTranslation();
  const [done, setDone] = useState(false);
  const label = done ? t("common.copied") : t("common.copy");
  return (
    <Button
      type="button"
      variant={compact ? "ghost" : "outline"}
      size={compact ? "icon-xs" : "sm"}
      aria-label={compact ? label : undefined}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(value);
          setDone(true);
          toast.success(t("common.copiedToClipboard"));
          setTimeout(() => setDone(false), 1500);
        } catch {
          toast.error(t("common.copyRefused"));
        }
      }}
    >
      {done ? <Check /> : <Copy />}
      {!compact && label}
    </Button>
  );
}
