import type { Metadata } from "next"

import { StartCall } from "@/components/demo/start-call"
import { SectionTag } from "@/components/section-tag"
import { SiteHeader } from "@/components/site-header"

export const metadata: Metadata = { title: "Demo call" }

export default function DemoPage() {
  return (
    <>
      <SiteHeader />
      <main className="mx-auto w-full max-w-6xl px-6 pt-10 pb-24">
        <SectionTag>Live demo</SectionTag>
        <h1 className="mt-4 max-w-xl text-4xl font-medium tracking-tight text-balance">
          Play the insurer. bettr will call you.
        </h1>
        <p className="mt-3 max-w-xl text-muted-foreground">
          You answer as an insurance representative and hold facts the agent
          does not have. Reply however you like: interrupt, stay vague or change
          your mind. All patients and claims are made up.
        </p>
        <StartCall />
      </main>
    </>
  )
}
