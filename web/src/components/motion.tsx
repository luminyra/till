import { MotionConfig, motion } from "motion/react";
import type { ReactNode } from "react";

// The console's own animations use Motion: pages, freshly loaded content
// and the rows of a table. shadcn's components keep their CSS transitions.
// Motion sets styles through the DOM, which the CSP's style-src allows.

export const ease = [0.22, 1, 0.36, 1] as const;

// MotionProvider sets the default timing and turns movement off when the
// system asks for reduced motion.
export function MotionProvider({ children }: { children: ReactNode }) {
  return (
    <MotionConfig reducedMotion="user" transition={{ duration: 0.3, ease }}>
      {children}
    </MotionConfig>
  );
}

// FadeIn brings freshly loaded content in.
export function FadeIn({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <motion.div className={className} initial={{ opacity: 0, y: 8 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.35, ease }}>
      {children}
    </motion.div>
  );
}
