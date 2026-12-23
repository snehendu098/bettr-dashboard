import type { Metadata } from "next"

import { LiveCall } from "@/components/demo/live-call"
import { SiteHeader } from "@/components/site-header"

export const metadata: Metadata = {
  title: "Your call",
  robots: { index: false },
}

export default async function CallPage({
  params,
}: {
  params: Promise<{ id: string }>
}) {
  const { id } = await params
  return (
    <>
      <SiteHeader />
      <main className="mx-auto w-full max-w-6xl px-6 pt-6 pb-24">
        <LiveCall key={id} id={id} />
      </main>
    </>
  )
}
