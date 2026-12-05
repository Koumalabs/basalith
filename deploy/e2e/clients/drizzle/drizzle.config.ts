import { defineConfig } from "drizzle-kit"

export default defineConfig({
  dialect: "postgresql",
  out: "./migrations",
  dbCredentials: { url: process.env.DIRECT_URL! },
})
