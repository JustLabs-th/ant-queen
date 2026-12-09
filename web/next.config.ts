import type { NextConfig } from "next";

// The admin pages show captured prompts and answers, text anyone could have written. This limits what they may
// load and, with connect-src, where a script that slipped in could send what it reads. Next.js inlines its own
// start-up scripts, so scripts keep 'unsafe-inline'. Development (next dev) also needs eval and a websocket, so
// the policy applies to production builds only.
const contentSecurityPolicy = [
  "default-src 'self'",
  "script-src 'self' 'unsafe-inline'",
  "style-src 'self' 'unsafe-inline'",
  "img-src 'self' data: blob:",
  "font-src 'self' data:",
  "connect-src 'self'",
  "object-src 'none'",
  "base-uri 'self'",
  "form-action 'self'",
  "frame-ancestors 'none'",
].join("; ");

const config: NextConfig = {
  basePath: "/admin",
  output: "standalone",
  poweredByHeader: false,
  async headers() {
    if (process.env.NODE_ENV !== "production") return [];
    return [
      {
        source: "/:path*",
        headers: [{ key: "Content-Security-Policy", value: contentSecurityPolicy }],
      },
    ];
  },
};
export default config;
