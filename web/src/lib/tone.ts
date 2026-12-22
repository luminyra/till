// tone is the color a state of till's reads in, beside its name. Payments,
// refunds, subscriptions, invoices, disputes, reconciliations, transfers
// and audit events share their words, and each word one tone.
export type Tone = "ok" | "warn" | "bad" | "off" | "info";

const words: Record<string, Tone> = {
  // done, and as it should be
  succeeded: "ok",
  success: "ok",
  active: "ok",
  paid: "ok",
  posted: "ok",
  ok: "ok",
  won: "ok",
  // under way
  processing: "info",
  trialing: "info",
  open: "info",
  under_review: "info",
  warning_under_review: "info",
  appeal_under_review: "info",
  prevented: "off",
  // waits for someone
  pending: "warn",
  requires_action: "warn",
  incomplete: "warn",
  past_due: "warn",
  problems: "warn",
  // failed, or needs an answer now
  failed: "bad",
  unpaid: "bad",
  uncollectible: "bad",
  needs_response: "bad",
  warning_needs_response: "bad",
  appeal_needs_response: "bad",
  lost: "bad",
};

export function toneOf(state: string | undefined): Tone {
  return (state && Object.hasOwn(words, state) && words[state]) || "off";
}
