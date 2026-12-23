"use client"

import { useRouter } from "next/navigation"
import { useEffect, useState } from "react"

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Skeleton } from "@/components/ui/skeleton"
import { ApiError, request, usd, type Scenario } from "@/lib/api"
import { cn } from "@/lib/utils"

export function StartCall() {
  const router = useRouter()
  const [options, setOptions] = useState<{
    live: boolean
    scenarios: Scenario[]
  }>()
  const [scenario, setScenario] = useState("")
  const [phone, setPhone] = useState("")
  const [code, setCode] = useState("")
  const [consent, setConsent] = useState(false)
  const [codeSent, setCodeSent] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<ApiError>()

  useEffect(() => {
    request<{ live: boolean; scenarios: Scenario[] }>("/api/demo/scenarios")
      .then((d) => {
        setOptions(d)
        setScenario(d.scenarios[0].id)
      })
      .catch(setError)
  }, [])

  const number = phone.replace(/[\s().-]/g, "")

  async function run(fn: () => Promise<void>) {
    setBusy(true)
    setError(undefined)
    try {
      await fn()
    } catch (e) {
      setError(e as ApiError)
      setBusy(false)
    }
  }

  const sendCode = () =>
    run(async () => {
      await request("/api/demo/codes", { phone: number })
      setCodeSent(true)
      setBusy(false)
    })

  const call = () =>
    run(async () => {
      const { investigation_id } = await request<{ investigation_id: string }>(
        "/api/demo/calls",
        { scenario_id: scenario, phone: number, code: code.trim(), consent }
      )
      // Stay busy until the next page replaces this one, to avoid a second call.
      router.push(`/demo/${investigation_id}`)
    })

  if (!options) {
    return error ? (
      <Problem error={error} className="mt-10 max-w-xl" />
    ) : (
      <Skeleton className="mt-10 h-96" />
    )
  }

  return (
    <form
      className="mt-10 grid gap-10 lg:grid-cols-[1fr_22rem]"
      onSubmit={(e) => {
        e.preventDefault()
        if (!busy) (codeSent ? call : sendCode)()
      }}
    >
      <fieldset>
        <legend className="mb-3 text-sm font-medium">
          1. Choose a situation
        </legend>
        <div className="divide-y rounded-xl border">
          {options.scenarios.map((s) => (
            <label
              key={s.id}
              className={cn(
                "grid cursor-pointer grid-cols-[auto_1fr_auto] items-baseline gap-x-3 p-4 transition-colors first:rounded-t-xl last:rounded-b-xl hover:bg-muted/50 has-focus-visible:ring-3 has-focus-visible:ring-ring/50",
                scenario === s.id && "bg-muted"
              )}
            >
              <input
                type="radio"
                name="scenario"
                value={s.id}
                checked={scenario === s.id}
                onChange={() => setScenario(s.id)}
                className="accent-signal outline-none"
              />
              <span className="font-medium">{s.title}</span>
              <span className="text-sm tabular-nums">
                {usd(s.outstanding_cents)}
              </span>
              <span className="col-start-2 text-sm text-muted-foreground">
                {s.known_issue}
              </span>
            </label>
          ))}
        </div>
      </fieldset>

      <div className="flex flex-col gap-4">
        <h2 className="text-sm font-medium">2. Get the call</h2>
        {!options.live && (
          <Alert>
            <AlertTitle>Simulator mode</AlertTitle>
            <AlertDescription>
              No phone will ring. Use code 000000 and answer in the terminal.
            </AlertDescription>
          </Alert>
        )}
        <div className="grid gap-2">
          <Label htmlFor="phone">Your mobile number</Label>
          <Input
            id="phone"
            type="tel"
            autoComplete="tel"
            placeholder="+1 415 555 0123"
            value={phone}
            required
            disabled={codeSent}
            aria-describedby="phone-help"
            aria-invalid={error?.code === "phone"}
            onChange={(e) => setPhone(e.target.value)}
          />
          <p id="phone-help" className="text-xs text-muted-foreground">
            US, Canada or India, with country code. We erase the full number
            when your claim closes, within 24 hours at most.
          </p>
        </div>
        <Label className="items-start leading-snug font-normal">
          <Checkbox
            checked={consent}
            onCheckedChange={setConsent}
            className="mt-0.5"
          />
          I agree to get one text code and an automated call from an AI voice at
          this number, plus any follow-up call I ask for. The conversation is
          transcribed and shown on the next page.
        </Label>
        {codeSent && (
          <div className="grid gap-2">
            <Label htmlFor="code">Code we texted you</Label>
            <Input
              id="code"
              inputMode="numeric"
              autoComplete="one-time-code"
              maxLength={10}
              value={code}
              required
              autoFocus
              aria-invalid={error?.code === "code"}
              onChange={(e) => setCode(e.target.value)}
            />
          </div>
        )}
        {error && <Problem error={error} />}
        <Button
          type="submit"
          size="lg"
          className="rounded-full"
          disabled={busy || !consent || !number || (codeSent && !code)}
        >
          {busy ? "One moment…" : codeSent ? "Call me now" : "Text me a code"}
        </Button>
        {codeSent && (
          <Button
            type="button"
            variant="ghost"
            disabled={busy}
            onClick={() => {
              setCodeSent(false)
              setCode("")
              setError(undefined)
            }}
          >
            Use a different number
          </Button>
        )}
      </div>
    </form>
  )
}

function Problem({
  error,
  className,
}: {
  error: ApiError
  className?: string
}) {
  return (
    <Alert variant="destructive" className={className}>
      <AlertDescription>{error.message}</AlertDescription>
    </Alert>
  )
}
