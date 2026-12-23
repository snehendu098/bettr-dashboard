export type Scenario = {
  id: string
  title: string
  claim_number: string
  payer: string
  known_issue: string
  outstanding_cents: number
}

export type PayerCase = {
  payer: string
  claim_number: string
  status: string
  reason: string
  facts: [string, string][]
  twist: string
  follow_up: string
}

export type Finding = {
  field: string
  value: string
  certainty: "confirmed" | "uncertain"
  evidence: string
}

export type Result = {
  summary: string
  unresolved_questions: string[]
  findings: Finding[]
  next_action: string
  human_review: boolean
  end_reason: string
}

export type CallStatus =
  "dialing" | "in_progress" | "completed" | "no_answer" | "failed"

export type Investigation = {
  id: string
  status: CallStatus
  scenario_id: string
  case_id: string
  attempt: number
  phone_last4: string
  claim: {
    claim_number: string
    hospital: string
    payer: string
    patient: string
    service_date: string
    procedure: string
    billed_cents: number
    paid_cents: number
    known_issue: string
  }
}

export type CaseState =
  | "queued"
  | "calling"
  | "awaiting_review"
  | "follow_up_scheduled"
  | "resolved"
  | "escalated"
  | "failed"
  | "cancelled"

export type RecoveryCase = {
  id: string
  state: CaseState
  detail: string
  follow_up_at: string | null
  hospital_claim_id: string
  review: { action: string; status: "open" | "approved" | "rejected" } | null
  calls: {
    id: string
    attempt: number
    status: CallStatus
    written_back: boolean
  }[]
  timeline: { state: CaseState; detail: string; at: string }[]
}

export type HospitalClaim = {
  claim: {
    status: string
    billed_cents: number
    expected_cents: number
    paid_cents: number
  }
  notes: { at: string; result: Result }[]
}

export type CallEvent = { id: number; at: string } & (
  | { kind: "status"; payload: { status: CallStatus; reason?: string } }
  | { kind: "transcript"; payload: { role: "agent" | "caller"; text: string } }
  | { kind: "interrupt"; payload: { heard: string; after_ms: number | null } }
  | {
      kind: "tool_call"
      payload: { name: string; args: Record<string, string> }
    }
  | { kind: "tool_result"; payload: { name: string; ok: boolean; ms: number } }
  | { kind: "finding"; payload: Finding }
  | { kind: "metric"; payload: { name: string; value: number } }
  | { kind: "result"; payload: Result }
  | { kind: "review_requested"; payload: { reason: string } }
  | { kind: "silence" | "reconnected" | "agent_error"; payload: object }
)

export class ApiError extends Error {
  constructor(
    readonly code: string,
    message: string
  ) {
    super(message)
  }
}

export async function request<T>(path: string, body?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(path, {
      method: body ? "POST" : "GET",
      headers: body ? { "Content-Type": "application/json" } : undefined,
      body: body ? JSON.stringify(body) : undefined,
      cache: "no-store",
    })
  } catch {
    throw new ApiError("offline", "Could not reach bettr. Please try again.")
  }
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => null)
  if (!res.ok || data === null) {
    throw new ApiError(
      data?.error ?? "internal",
      data?.message ?? "Something went wrong. Please try again."
    )
  }
  return data
}

export function usd(cents: number) {
  return (cents / 100).toLocaleString("en-US", {
    style: "currency",
    currency: "USD",
  })
}

export function label(id: string) {
  const s = id.replaceAll("_", " ")
  return s[0].toUpperCase() + s.slice(1)
}
