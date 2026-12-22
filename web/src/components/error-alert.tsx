import { CircleAlert } from "lucide-react";

import { Alert, AlertDescription } from "@/components/ui/alert";

// ErrorAlert says what failed, or nothing when nothing did.
export function ErrorAlert({ error, className }: { error?: Error | string | null; className?: string }) {
  if (!error) return null;
  return (
    <Alert variant="destructive" className={className}>
      <CircleAlert />
      <AlertDescription className="break-words">{typeof error === "string" ? error : error.message}</AlertDescription>
    </Alert>
  );
}
