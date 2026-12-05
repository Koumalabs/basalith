import { expect, test } from "vitest";
import { LEGAL_VARS, readLegal } from "../src/legal";

test("production without the variables fails and names them all", () => {
  expect(() => readLegal({ VERCEL_ENV: "production", LEGAL_SIREN: "123" })).toThrow(
    "Missing legal notice variables: LEGAL_PUBLISHER_NAME, LEGAL_PUBLISHER_STATUS, LEGAL_TRADE_NAME, LEGAL_ADDRESS, LEGAL_PHONE, LEGAL_EMAIL, LEGAL_DIRECTOR",
  );
});
test("an empty value counts as missing in production", () => {
  const env = Object.fromEntries(LEGAL_VARS.map(k => [k, "x"]));
  expect(() => readLegal({ ...env, VERCEL_ENV: "production", LEGAL_EMAIL: " " })).toThrow("LEGAL_EMAIL");
});
test("preview and local builds use example values", () => {
  const l = readLegal({ VERCEL_ENV: "preview" });
  for (const k of LEGAL_VARS) expect(l[k]).toMatch(/^Example/);
});
test("production with every variable returns them", () => {
  const env = Object.fromEntries(LEGAL_VARS.map(k => [k, `v-${k}`]));
  expect(readLegal({ ...env, VERCEL_ENV: "production" }).LEGAL_SIREN).toBe("v-LEGAL_SIREN");
});
