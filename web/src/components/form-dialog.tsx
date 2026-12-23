import { ErrorAlert } from "@luminyra/console/error-alert";
import { useAction } from "@luminyra/console/lib/use-action";
import { Button } from "@luminyra/console/ui/button";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@luminyra/console/ui/dialog";
import { FieldGroup } from "@luminyra/console/ui/field";
import { Spinner } from "@luminyra/console/ui/spinner";
import { cn } from "cn";
import { TriangleAlert } from "lucide-react";
import { type ReactElement, type ReactNode, useId, useState } from "react";
import type { FieldValues, UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

// Review is what a form is about to do, put to the operator once more.
export interface Review {
  text: ReactNode;
  confirmLabel: string;
}

// FormDialog is a react-hook-form form in a dialog. Submitting validates
// the form, runs onSubmit and, when it succeeds, closes the dialog with a
// short confirmation; when it fails, the dialog stays open and says why.
// With review, submitting first says what is about to happen, and only
// confirming that runs onSubmit. The trigger, when given, opens the dialog;
// either way the caller resets the form in onOpenChange as it opens.
export function FormDialog<T extends FieldValues, R>({
  form,
  trigger,
  open,
  onOpenChange,
  onSubmit,
  review,
  title,
  description,
  submitLabel,
  done,
  destructive,
  children,
}: {
  form: UseFormReturn<T, unknown, R>;
  trigger?: ReactElement;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSubmit: (values: R) => Promise<unknown>;
  review?: (values: R) => Review;
  title: string;
  description?: ReactNode;
  submitLabel: string;
  // done is the confirmation shown after a successful submit.
  done: string;
  destructive?: boolean;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const id = useId();
  const [asked, setAsked] = useState<{ values: R; review: Review } | null>(null);
  const submit = useAction({
    mutationFn: onSubmit,
    meta: { inline: true },
    onSuccess: () => {
      onOpenChange(false);
      toast.success(done);
    },
  });
  const change = (next: boolean) => {
    // What is under way is not walked away from: its answer shows here.
    if (submit.isPending) return;
    if (next) {
      submit.reset();
      setAsked(null);
    }
    onOpenChange(next);
  };
  const sent = (values: R) => {
    if (!open) return;
    if (!review) return submit.mutate(values);
    submit.reset();
    setAsked({ values, review: review(values) });
  };
  return (
    <Dialog open={open} onOpenChange={change}>
      {trigger && <DialogTrigger render={trigger} />}
      <DialogContent className="max-h-[90svh] grid-rows-[auto_minmax(0,1fr)_auto] sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          {description && <DialogDescription>{description}</DialogDescription>}
        </DialogHeader>
        <form id={id} noValidate onSubmit={form.handleSubmit(sent)} className={cn("-mx-6 overflow-y-auto px-6 py-1", asked && "hidden")}>
          <FieldGroup className="gap-5">
            {children}
            <ErrorAlert error={submit.error} />
          </FieldGroup>
        </form>
        {asked && (
          <div className="flex min-w-0 flex-col gap-5 py-1">
            <div className="flex items-start gap-3 rounded-xl bg-muted p-4 text-sm" role="alert">
              <TriangleAlert className={cn("mt-0.5 size-4 shrink-0", destructive ? "text-destructive" : "text-warning")} aria-hidden="true" />
              <div className="min-w-0 text-pretty break-words">{asked.review.text}</div>
            </div>
            <ErrorAlert error={submit.error} />
          </div>
        )}
        <DialogFooter>
          {asked ? (
            <>
              <Button key="back" variant="ghost" disabled={submit.isPending} onClick={() => { setAsked(null); submit.reset(); }}>
                {t("common.back")}
              </Button>
              <Button key="confirm" autoFocus variant={destructive ? "danger" : "default"} disabled={submit.isPending} onClick={() => open && submit.mutate(asked.values)}>
                {submit.isPending && <Spinner />}
                {asked.review.confirmLabel}
              </Button>
            </>
          ) : (
            <>
              <DialogClose render={<Button key="cancel" variant="ghost" />}>{t("common.cancel")}</DialogClose>
              <Button key="submit" type="submit" form={id} variant={destructive && !review ? "danger" : "default"} disabled={submit.isPending}>
                {submit.isPending && <Spinner />}
                {submitLabel}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
