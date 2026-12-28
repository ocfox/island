import { svelte } from "@sveltejs/vite-plugin-svelte";
import tailwindcss from "@tailwindcss/vite";
import type { ProxyOptions } from "vite";
import { defineConfig } from "vite";

const upstream = (process.env.RADIO_PROXY || "https://radio.wren.asia").replace(/\/+$/, "");
const wsUpstream = upstream.replace(/^http/, "ws");
const rawDevCookie = (process.env.RADIO_DEV_COOKIE || "").trim();
const devCookie =
  rawDevCookie && !rawDevCookie.includes("=")
    ? `radio_session=${rawDevCookie}`
    : rawDevCookie;

function attachUpstreamHeaders(proxy: Parameters<NonNullable<ProxyOptions["configure"]>>[0]) {
  proxy.on("proxyReq", (proxyReq, req) => {
    proxyReq.setHeader("Origin", upstream);
    if (devCookie && !req.headers.cookie?.includes("radio_session=")) {
      const existing = req.headers.cookie ? `${req.headers.cookie}; ` : "";
      proxyReq.setHeader("Cookie", `${existing}${devCookie}`);
    }
  });
  proxy.on("proxyReqWs", (proxyReq, req) => {
    proxyReq.setHeader("Origin", upstream);
    if (devCookie && !req.headers.cookie?.includes("radio_session=")) {
      const existing = req.headers.cookie ? `${req.headers.cookie}; ` : "";
      proxyReq.setHeader("Cookie", `${existing}${devCookie}`);
    }
  });
  proxy.on("proxyRes", (proxyRes) => {
    const sc = proxyRes.headers["set-cookie"];
    if (Array.isArray(sc)) {
      proxyRes.headers["set-cookie"] = sc.map((c) =>
        c.replace(/;\s*Secure/gi, "").replace(/;\s*Domain=[^;]+/gi, ""),
      );
    }
  });
}

const commonProxy: ProxyOptions = {
  target: upstream,
  changeOrigin: true,
  secure: true,
  configure: attachUpstreamHeaders,
};

export default defineConfig({
  plugins: [tailwindcss(), svelte()],
  resolve: {
    alias: {
      $lib: "/src/lib",
    },
  },
  build: {
    outDir: "../dist",
    emptyOutDir: true,
    target: "es2022",
  },
  server: {
    port: 5173,
    proxy: {
      "/api": commonProxy,
      "/auth": commonProxy,
      "/ws": {
        target: wsUpstream,
        changeOrigin: true,
        secure: true,
        ws: true,
        configure: attachUpstreamHeaders,
      },
    },
  },
});
