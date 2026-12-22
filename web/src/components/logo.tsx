import { cn } from "cn";

// Logo is till's mark, the same art as its README and the Luminyra site.
export function Logo({ className }: { className?: string }) {
  return <img src={`${import.meta.env.BASE_URL}logo.webp`} alt="" width={64} height={64} className={cn("rounded-[22%] shadow-xs ring-1 ring-foreground/10", className)} />;
}
