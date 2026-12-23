"use client"

import { useRouter } from "next/navigation"
import { useCallback, useEffect, useState } from "react"

import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { Skeleton } from "@/components/ui/skeleton"
import {
  label,
  request,
  usd,
  type CaseState,
  type HospitalClaim,
  type RecoveryCase,
} from "@/lib/api"
import { cn } from "@/lib/utils"

const STATE: Record<CaseState, string> = {
  queued: "Call queued",
  calling: "Calling the insurer",
  awaiting_review: "Waiting for approval",
  follow_up_scheduled: "Follow-up scheduled",
  resolved: "Paid",
  escalated: "Handed to a person",
  failed: "Could not be completed",
  cancelled: "Closed",
}

const CLOSED: CaseState[] = ["resolved", "escalated", "failed", "cancelled"]

/** What happens to the claim after the call. */
export function CasePanel({
  caseId,
  investigationId,
}: {
  caseId: string
  investigationId: string
}) {
  const router = useRouter()
  const [current, setCurrent] = useState<RecoveryCase>()
  const [hospital, setHospital] = useState<HospitalClaim>()
  const [error, setError] = useState("")
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    const c = await request<RecoveryCase>(`/api/cases/${caseId}`)
    setCurrent(c)
    setHospital(
      await request<HospitalClaim>(`/rcm/claims/${c.hospital_claim_id}`)
    )
    return c
  }, [caseId])

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>
    let stopped = false
    async function poll() {
      let done = false
      try {
        done = CLOSED.includes((await load()).state)
        setError("")
      } catch (e) {
        setError((e as Error).message)
      }
      if (!stopped && !done) timer = setTimeout(poll, 2000)
    }
    poll()
    return () => {
      stopped = true
      clearTimeout(timer)
    }
  }, [load])

  async function act(fn: () => Promise<unknown>) {
    setBusy(true)
    setError("")
    try {
      await fn()
      await load()
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  if (!current) {
    return error ? (
      <Alert variant="destructive" className="mt-6">
        <AlertDescription>{error}</AlertDescription>
      </Alert>
    ) : (
      <Skeleton className="mt-6 h-56" />
    )
  }

  const { state, review } = current
  const decide = (approve: boolean) =>
    act(() => request(`/api/cases/${caseId}/review`, { approve }))
  const later = current.calls.find(
    (c) =>
      c.id !== investigationId &&
      (c.status === "dialing" || c.status === "in_progress")
  )

  return (
    <div className="mt-4 grid items-start gap-4 lg:grid-cols-2">
      <Card>
        <CardHeader>
          <CardDescription>Recovery</CardDescription>
          <CardTitle
            className={cn("text-xl", state === "resolved" && "text-success")}
            role="status"
          >
            {STATE[state]}
          </CardTitle>
        </CardHeader>
        <CardContent className="grid gap-4 text-sm">
          {current.detail && <p>{current.detail}</p>}
          {state === "awaiting_review" && review && (
            <div className="grid gap-3">
              <p className="text-muted-foreground">
                You are now the hospital. Suggested step:{" "}
                <span className="text-foreground">{label(review.action)}</span>.
                Approving records that the hospital has done it.
              </p>
              <div className="flex flex-wrap gap-2">
                <Button disabled={busy} onClick={() => decide(true)}>
                  Approve and mark done
                </Button>
                <Button
                  variant="outline"
                  disabled={busy}
                  onClick={() => decide(false)}
                >
                  Reject
                </Button>
              </div>
            </div>
          )}
          {state === "follow_up_scheduled" && (
            <div className="grid gap-3">
              {current.follow_up_at && (
                <p className="text-muted-foreground">
                  A real claim would be called again on{" "}
                  {new Date(current.follow_up_at).toLocaleDateString([], {
                    dateStyle: "long",
                  })}
                  . Skip the wait and see what it remembers.
                </p>
              )}
              <Button
                className="justify-self-start"
                disabled={busy}
                onClick={() =>
                  act(async () => {
                    const next = await request<{ investigation_id: string }>(
                      `/api/cases/${caseId}/calls`,
                      {}
                    )
                    router.push(`/demo/${next.investigation_id}`)
                  })
                }
              >
                Call me back now
              </Button>
            </div>
          )}
          {later && (
            <Button
              variant="outline"
              className="justify-self-start"
              onClick={() => router.push(`/demo/${later.id}`)}
            >
              Watch the current call
            </Button>
          )}
          {error && (
            <p role="alert" className="text-destructive">
              {error}
            </p>
          )}
          <ol className="grid gap-2 border-t pt-4">
            {current.timeline.map((t, i) => (
              <li key={i} className="flex justify-between gap-3">
                <span>{STATE[t.state]}</span>
                <time
                  dateTime={t.at}
                  className="shrink-0 text-xs text-muted-foreground tabular-nums"
                >
                  {new Date(t.at).toLocaleTimeString([], { hour12: false })}
                </time>
              </li>
            ))}
          </ol>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardDescription>
            Hospital billing system (simulated, separate database)
          </CardDescription>
          <CardTitle className="text-xl">
            {hospital ? label(hospital.claim.status) : "Loading"}
          </CardTitle>
        </CardHeader>
        {hospital && (
          <CardContent className="grid gap-4 text-sm">
            <p>
              {usd(hospital.claim.paid_cents)} paid. Contract rate{" "}
              {usd(hospital.claim.expected_cents)}, billed{" "}
              {usd(hospital.claim.billed_cents)}.
            </p>
            <div>
              <p className="text-xs text-muted-foreground">Filed by bettr</p>
              {hospital.notes.length === 0 && <p>Nothing yet.</p>}
              <ul className="mt-1 grid gap-2">
                {hospital.notes.map((n) => (
                  <li key={n.at}>
                    {label(n.result.next_action)}: {n.result.summary}
                  </li>
                ))}
              </ul>
            </div>
            {hospital.claim.status !== "paid" && !CLOSED.includes(state) && (
              <div className="grid gap-2 border-t pt-4">
                <p className="text-muted-foreground">
                  bettr marks a claim paid only when this system posts the
                  money, never because someone promised it on a call.
                </p>
                <Button
                  variant="outline"
                  className="justify-self-start"
                  disabled={busy}
                  onClick={() =>
                    act(() =>
                      request(
                        `/rcm/claims/${current.hospital_claim_id}/payment`,
                        {}
                      )
                    )
                  }
                >
                  Post the insurer&apos;s payment
                </Button>
              </div>
            )}
          </CardContent>
        )}
      </Card>
    </div>
  )
}
