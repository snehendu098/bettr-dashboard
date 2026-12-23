export function SectionTag({ children }: { children: React.ReactNode }) {
  return (
    <span className="inline-flex w-fit items-center gap-1.5 rounded-md border bg-card px-2 py-1 text-xs">
      <span className="size-1.5 rounded-full bg-signal" aria-hidden />
      {children}
    </span>
  )
}
