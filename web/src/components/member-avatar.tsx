import { cn } from "cn";

import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { initials, tintOf } from "@/lib/avatar";

const sizes = { sm: "size-7 text-[0.65rem]", md: "size-10 text-sm", lg: "size-20 text-2xl" } as const;

// MemberAvatar is a person's initials on a tint of their own, by their name.
export function MemberAvatar({ name, size = "md", className }: { name: string; size?: keyof typeof sizes; className?: string }) {
  return (
    <Avatar className={cn("rounded-full", sizes[size], className)}>
      <AvatarFallback className={cn("font-semibold", tintOf(name))}>{initials(name)}</AvatarFallback>
    </Avatar>
  );
}
