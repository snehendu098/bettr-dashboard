import type { NextConfig } from "next"

// In production the reverse proxy routes these paths before Next sees them.
const nextConfig: NextConfig = {
  rewrites: async () => [
    {
      source: "/api/:path*",
      destination: `${process.env.API_URL ?? "http://localhost:8080"}/api/:path*`,
    },
    {
      source: "/payer/:path*",
      destination: `${process.env.PAYER_URL ?? "http://localhost:8082"}/payer/:path*`,
    },
  ],
}

export default nextConfig
