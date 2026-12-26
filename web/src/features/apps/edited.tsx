import { ErrorAlert } from "@luminyra/console/error-alert";
import { useAction } from "@luminyra/console/lib/use-action";
import { Row } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { Spinner } from "@luminyra/console/ui/spinner";
import { Unsaved } from "@luminyra/console/unsaved";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

// Edited is a setting that is saved for itself once it changed.
export function Edited<T>({ title, description, value, onSave, children }: { title: string; description: ReactNode; value: T; onSave: (v: T) => Promise<unknown>; children: (value: T, set: (v: T) => void) => ReactNode }) {
  const { t } = useTranslation();
  const [now, setNow] = useState(value);
  const save = useAction({ mutationFn: () => onSave(now), meta: { inline: true }, onSuccess: () => toast.success(t("common.saved")) });
  const changed = JSON.stringify(now) !== JSON.stringify(value);
  return (
    <Row title={title} description={description}>
      <Unsaved dirty={changed} />
      <form className="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        {children(now, setNow)}
        <ErrorAlert error={save.error} />
        {changed && (
          <div className="flex items-center gap-2">
            <Button type="submit" disabled={save.isPending}>
              {save.isPending && <Spinner />}
              {t("common.save")}
            </Button>
            <Button type="button" variant="ghost" onClick={() => { setNow(value); save.reset(); }}>{t("common.discard")}</Button>
          </div>
        )}
      </form>
    </Row>
  );
}
