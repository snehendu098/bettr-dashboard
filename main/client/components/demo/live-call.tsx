"use client"

import Link from "next/link"
import { useEffect, useRef, useState } from "react"

import { CasePanel } from "@/components/demo/case-panel"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { buttonVariants } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { Skeleton } from "@/components/ui/skeleton"
import { useCallEvents } from "@/hooks/use-call-events"
import {
  label,
  request,
  usd,
  type CallEvent,
  type CallStatus,
  type Finding,
  type Investigation,
  type PayerCase,
  type Result,
} from "@/lib/api"
import { cn } from "@/lib/utils"

const STATUS: Record<CallStatus, string> = {
  dialing: "Calling you",
  in_progress: "On the call",
  completed: "Call finished",
  no_answer: "No answer",
  failed: "Call failed",
}

type Line = { id: number; role: "agent" | "caller"; text: string; cut?: string }

function summarize(events: CallEvent[]) {
  const lines: Line[] = []
  const findings = new Map<string, Finding>()
  const latencies: number[] = []
  let status: CallStatus | undefined
  let reason: string | undefined
  let result: Result | undefined
  for (const e of events) {
    switch (e.kind) {
      case "status":
        status = e.payload.status
        reason = e.payload.reason
        break
      case "transcript":
        lines.push({ id: e.id, ...e.payload })
        break
      case "interrupt": {
        const last = lines.at(-1)
        if (last?.role === "agent") last.cut = e.payload.heard
        break
      }
      case "finding": {
        const { field, value } = e.payload
        findings.set(
          field === "required_document" ? field + value : field,
          e.payload
        )
        break
      }
      case "metric":
        if (e.payload.name === "first_token_ms") latencies.push(e.payload.value)
        break
      case "result":
        result = e.payload
        break
    }
  }
  latencies.sort((a, b) => a - b)
  return {
    lines,
    status,
    reason,
    result,
    findings: result?.findings ?? [...findings.values()],
    medianMs: latencies[Math.floor(latencies.length / 2)],
  }
}

export function LiveCall({ id }: { id: string }) {
  const [investigation, setInvestigation] = useState<Investigation>()
  const [card, setCard] = useState<PayerCase>()
  const [error, setError] = useState("")
  const { events, connected } = useCallEvents(id)

  useEffect(() => {
    request<Investigation>(`/api/investigations/${id}`)
      .then(async (inv) => {
        setInvestigation(inv)
        setCard(await request<PayerCase>(`/payer/cases/${inv.scenario_id}`))
      })
      .catch((e: Error) => setError(e.message))
  }, [id])

  if (!investigation) {
    return error ? (
      <Alert variant="destructive" className="max-w-xl">
        <AlertDescription>{error}</AlertDescription>
      </Alert>
    ) : (
      <Skeleton className="h-[32rem]" />
    )
  }

  const call = summarize(events)
  const status = call.status ?? investigation.status
  const live = status === "dialing" || status === "in_progress"
  const { claim } = investigation

  return (
    <>
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <p
            className="flex items-center gap-2 text-sm text-muted-foreground"
            role="status"
          >
            <span
              aria-hidden
              className={cn(
                "size-2 rounded-full bg-muted-foreground",
                live && "animate-pulse bg-signal motion-reduce:animate-none",
                status === "completed" && "bg-success",
                status === "failed" && "bg-destructive"
              )}
            />
            {STATUS[status]}
            {status === "dialing" &&
              ` on the number ending ${investigation.phone_last4}`}
            {live && !connected && " · reconnecting to live updates"}
          </p>
          <h1 className="mt-1 text-2xl font-medium tracking-tight">
            Claim {claim.claim_number}
            {investigation.attempt > 1 &&
              ` · follow-up call ${investigation.attempt - 1}`}
          </h1>
          <p className="text-sm text-muted-foreground">
            {claim.hospital} · {claim.procedure} · {usd(claim.billed_cents)}{" "}
            billed
          </p>
        </div>
        {!live && (
          <Link
            href="/demo"
            className={cn(
              buttonVariants({ variant: "secondary", size: "lg" }),
              "rounded-full px-4"
            )}
          >
            Start another call
          </Link>
        )}
      </div>

      {call.reason && !live && (
        <Alert className="mt-6">
          <AlertDescription>{call.reason}</AlertDescription>
        </Alert>
      )}
      {call.result && <Outcome result={call.result} />}
      {!live && (
        <CasePanel caseId={investigation.case_id} investigationId={id} />
      )}

      <div className="mt-6 grid items-start gap-4 lg:grid-cols-[19rem_1fr_19rem]">
        <YourSide
          card={card}
          error={error}
          followUp={investigation.attempt > 1}
        />
        <Transcript lines={call.lines} live={live} />
        <div className="grid gap-4">
          <Findings findings={call.findings} />
          <Activity events={events} medianMs={call.medianMs} />
        </div>
      </div>
    </>
  )
}

function YourSide({
  card,
  error,
  followUp,
}: {
  card?: PayerCase
  error: string
  followUp: boolean
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>What only you know</CardTitle>
        <CardDescription>
          You work at {card?.payer ?? "the insurer"}. The agent cannot see this.
        </CardDescription>
      </CardHeader>
      <CardContent className="text-sm">
        {!card && (error || <Skeleton className="h-48" />)}
        {card && (
          <dl className="grid gap-3">
            {followUp && (
              <Row name="New since the last call" value={card.follow_up} />
            )}
            <Row
              name={followUp ? "Status last time" : "Status"}
              value={card.status}
            />
            <Row name="Real reason" value={card.reason} />
            {card.facts.map(([name, value]) => (
              <Row key={name} name={name} value={value} />
            ))}
            <Row name="Make it harder" value={card.twist} />
          </dl>
        )}
      </CardContent>
    </Card>
  )
}

function Row({ name, value }: { name: string; value: string }) {
  return (
    <div>
      <dt className="text-xs text-muted-foreground">{name}</dt>
      <dd>{value}</dd>
    </div>
  )
}

function Transcript({ lines, live }: { lines: Line[]; live: boolean }) {
  const box = useRef<HTMLDivElement>(null)
  const pinned = useRef(true)

  useEffect(() => {
    const el = box.current
    if (el && pinned.current) el.scrollTop = el.scrollHeight
  }, [lines.length])

  return (
    <Card>
      <CardHeader>
        <CardTitle>Conversation</CardTitle>
      </CardHeader>
      <CardContent>
        <div
          ref={box}
          role="log"
          aria-label="Call transcript"
          tabIndex={0}
          className="grid max-h-[36rem] content-start gap-4 overflow-y-auto outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
          onScroll={(e) => {
            const el = e.currentTarget
            pinned.current =
              el.scrollHeight - el.scrollTop - el.clientHeight < 40
          }}
        >
          {lines.length === 0 && (
            <p className="py-16 text-center text-sm text-muted-foreground">
              {live
                ? "Pick up when your phone rings. The conversation shows here."
                : "Nothing was said on this call."}
            </p>
          )}
          {lines.map((l) => (
            <div key={l.id} className="text-sm">
              <p
                className={cn(
                  "text-xs text-muted-foreground",
                  l.role === "agent" && "text-signal"
                )}
              >
                {l.role === "agent" ? "bettr" : "You"}
                {l.cut !== undefined && " · interrupted"}
              </p>
              <p className="mt-0.5 leading-relaxed">{l.text}</p>
            </div>
          ))}
        </div>
      </CardContent>
    </Card>
  )
}

function Findings({ findings }: { findings: Finding[] }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>What bettr learned</CardTitle>
      </CardHeader>
      <CardContent className="grid gap-4 text-sm">
        {findings.length === 0 && (
          <p className="text-muted-foreground">
            Facts appear here as you share them.
          </p>
        )}
        {findings.map((f) => (
          <div key={f.field + f.value}>
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs text-muted-foreground">
                {label(f.field)}
              </span>
              <Badge
                variant="outline"
                className={
                  f.certainty === "confirmed" ? "text-success" : "text-warning"
                }
              >
                {label(f.certainty)}
              </Badge>
            </div>
            <p className="mt-0.5">{f.value}</p>
            {f.certainty === "confirmed" && (
              <p className="mt-0.5 text-xs text-muted-foreground">
                “{f.evidence}”
              </p>
            )}
          </div>
        ))}
      </CardContent>
    </Card>
  )
}

function describe(e: CallEvent) {
  switch (e.kind) {
    case "tool_call":
      return e.payload.name === "record_finding"
        ? `Saved ${label(e.payload.args.field ?? "a fact").toLowerCase()}`
        : label(e.payload.name)
    case "tool_result":
      return e.payload.ok ? null : `${label(e.payload.name)} failed`
    case "interrupt":
      return "You interrupted, so it stopped talking"
    case "review_requested":
      return `Asked for a person: ${e.payload.reason}`
    case "silence":
      return "Noticed silence"
    case "reconnected":
      return "Connection dropped and resumed"
    case "agent_error":
      return "Recovered from an error"
    default:
      return null
  }
}

function Activity({
  events,
  medianMs,
}: {
  events: CallEvent[]
  medianMs?: number
}) {
  const items = events.flatMap((e) => {
    const text = describe(e)
    return text ? [{ id: e.id, at: e.at, text }] : []
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>Agent activity</CardTitle>
        {medianMs !== undefined && (
          <CardDescription>
            Median time to start a reply: {medianMs} ms, before speech is
            generated
          </CardDescription>
        )}
      </CardHeader>
      <CardContent className="text-sm">
        {items.length === 0 ? (
          <p className="text-muted-foreground">No actions yet.</p>
        ) : (
          <ol className="grid gap-2">
            {items.map((i) => (
              <li key={i.id} className="flex justify-between gap-3">
                <span>{i.text}</span>
                <time
                  dateTime={i.at}
                  className="shrink-0 text-xs text-muted-foreground tabular-nums"
                >
                  {new Date(i.at).toLocaleTimeString([], { hour12: false })}
                </time>
              </li>
            ))}
          </ol>
        )}
      </CardContent>
    </Card>
  )
}

function Outcome({ result }: { result: Result }) {
  return (
    <Card className="mt-6">
      <CardHeader>
        <CardDescription>Next step for the hospital</CardDescription>
        <CardTitle className="flex flex-wrap items-center gap-2 text-xl">
          {label(result.next_action)}
          {result.human_review && (
            <Badge variant="outline" className="text-warning">
              Needs a person&apos;s approval
            </Badge>
          )}
        </CardTitle>
      </CardHeader>
      <CardContent className="grid gap-4 text-sm md:grid-cols-2">
        <p className="leading-relaxed">{result.summary}</p>
        {result.unresolved_questions.length > 0 && (
          <div>
            <p className="text-xs text-muted-foreground">Still open</p>
            <ul className="mt-1 list-disc pl-4">
              {result.unresolved_questions.map((q) => (
                <li key={q}>{q}</li>
              ))}
            </ul>
          </div>
        )}
      </CardContent>
    </Card>
  )
}
