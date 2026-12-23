import { useEffect, useState } from "react"

import type { CallEvent } from "@/lib/api"

/** Follows a call live. The browser reconnects and resumes on its own. */
export function useCallEvents(id: string) {
  const [events, setEvents] = useState<CallEvent[]>([])
  const [connected, setConnected] = useState(true)

  useEffect(() => {
    const source = new EventSource(`/api/investigations/${id}/events`)
    source.onopen = () => setConnected(true)
    source.onerror = () => setConnected(false)
    source.onmessage = (m) => {
      const event: CallEvent = JSON.parse(m.data)
      setEvents((prev) =>
        prev.length && prev[prev.length - 1].id >= event.id
          ? prev
          : [...prev, event]
      )
      // Nothing follows a final status.
      if (
        event.kind === "status" &&
        !["dialing", "in_progress"].includes(event.payload.status)
      ) {
        source.close()
      }
    }
    return () => source.close()
  }, [id])

  return { events, connected }
}
