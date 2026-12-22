import { type ReactNode, useId } from "react";
import { type Control, Controller, type ControllerRenderProps, type FieldPath, type FieldValues } from "react-hook-form";

import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";

// FormField lays out one field of a react-hook-form form the way shadcn's
// Field does: its label, the control, a description and the field's
// validation error. The description sits outside the label, so the
// control's accessible name is the label alone.
export function FormField<T extends FieldValues, N extends FieldPath<T>, R = T>({
  control,
  name,
  label,
  description,
  className,
  children,
}: {
  control: Control<T, unknown, R>;
  name: N;
  label?: ReactNode;
  description?: ReactNode;
  className?: string;
  children: (field: ControllerRenderProps<T, N> & { id: string; "aria-invalid": boolean }) => ReactNode;
}) {
  // Two forms on a page may both have a "name".
  const id = `${useId()}-${name}`;
  return (
    <Controller
      control={control}
      name={name}
      render={({ field, fieldState }) => (
        <Field data-invalid={fieldState.invalid} className={className}>
          {label && <FieldLabel htmlFor={id}>{label}</FieldLabel>}
          {children({ ...field, id, "aria-invalid": fieldState.invalid })}
          {description && <FieldDescription>{description}</FieldDescription>}
          {fieldState.error && <FieldError errors={[fieldState.error]} />}
        </Field>
      )}
    />
  );
}
