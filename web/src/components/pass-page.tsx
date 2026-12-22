import type { ReactNode } from "react";

import { Logo } from "@/components/logo";

// PassPage is a page before the console: a pass on a blue field with the
// picture on its stub, as ward's own login page looks, which is where
// these pages lead.
export function PassPage({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="grid min-h-svh place-items-center bg-field p-4 sm:p-6">
      <title>{`${title} · till`}</title>
      <main className="pass grid w-full max-w-3xl overflow-hidden rounded-2xl bg-card [--notch:13px] [--stub:calc(100%-18rem)] max-md:max-w-md max-md:[mask:none]! md:min-h-96 md:grid-cols-[1fr_18rem]">
        <div className="flex flex-col items-start justify-center gap-5 p-8 sm:p-10">
          <Logo className="size-10" />
          {children}
        </div>
        <div className="relative hidden border-l-2 border-dashed border-card md:block">
          <img src={`${import.meta.env.BASE_URL}cover.webp`} alt="" className="absolute inset-0 size-full object-cover object-[34%_50%] dark:brightness-[.86]" />
        </div>
      </main>
    </div>
  );
}
