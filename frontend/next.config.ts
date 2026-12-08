import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  output: "standalone",
  poweredByHeader: false,
  async rewrites() {
    // Public ingress sends /api/v1 to the Go API. Browser requests need
    // the frontend session proxy first, before proceeding to that API.
    return [{ source: "/portal-api/v1/:path+", destination: "/api/v1/:path+" }];
  },
};

export default nextConfig;
