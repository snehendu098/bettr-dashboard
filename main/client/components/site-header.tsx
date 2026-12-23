import Link from "next/link"

export function SiteHeader() {
  return (
    <header className="mx-auto flex h-16 w-full max-w-6xl items-center justify-between px-6">
      <Link href="/" className="text-lg font-medium tracking-tight">
        bettr
      </Link>
      <Link
        href="/demo"
        className="text-sm text-muted-foreground transition-colors hover:text-foreground"
      >
        Start a demo call
      </Link>
    </header>
  )
}
