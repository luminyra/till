import { StatusPill } from "@/components/cells";
import { useLabel } from "@/hooks/use-label";
import { toneOf } from "@/lib/tone";

// State is the pill of a thing's state: its words are under group in the
// locales.
export function State({ group, state, pulse }: { group: string; state: string | undefined; pulse?: boolean }) {
  const label = useLabel();
  return (
    <StatusPill tone={toneOf(state)} pulse={pulse}>
      {label(group, state)}
    </StatusPill>
  );
}
