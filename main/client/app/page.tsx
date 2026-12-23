import Link from "next/link"

import { SiteHeader } from "@/components/site-header"
import { buttonVariants } from "@/components/ui/button"
import { cn } from "@/lib/utils"

// Placeholder until the full landing page is built.
export default function Page() {
  return (
    <>
      <SiteHeader />
      <main className="mx-auto w-full max-w-6xl px-6 pt-32">
        <h1 className="max-w-2xl text-5xl font-medium tracking-tight text-balance">
          Find out why claims go unpaid
        </h1>
        <p className="mt-4 max-w-lg text-muted-foreground">
          bettr calls the insurer, asks the right questions and tells your
          billing team what to do next.
        </p>
        <Link
          href="/demo"
          className={cn(
            buttonVariants({ size: "lg" }),
            "mt-8 rounded-full px-5"
          )}
        >
          Take a demo call
        </Link>
      </main>
    </>
  )
}
