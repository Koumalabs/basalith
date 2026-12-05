export const LEGAL_VARS = [
  "LEGAL_PUBLISHER_NAME",
  "LEGAL_PUBLISHER_STATUS",
  "LEGAL_TRADE_NAME",
  "LEGAL_SIREN",
  "LEGAL_ADDRESS",
  "LEGAL_PHONE",
  "LEGAL_EMAIL",
  "LEGAL_DIRECTOR",
] as const;

export type LegalVar = (typeof LEGAL_VARS)[number];
export type Legal = Record<LegalVar, string>;

const EXAMPLES: Legal = {
  LEGAL_PUBLISHER_NAME: "Example Publisher",
  LEGAL_PUBLISHER_STATUS: "Example status (individual entrepreneur)",
  LEGAL_TRADE_NAME: "Example Trade Name",
  LEGAL_SIREN: "Example SIREN 000 000 000",
  LEGAL_ADDRESS: "Example address, 00000 Example City, France",
  LEGAL_PHONE: "Example +00 0 00 00 00 00",
  LEGAL_EMAIL: "Example.contact@example.com",
  LEGAL_DIRECTOR: "Example Director",
};

// Production builds need every variable; any other build gets obvious examples.
export function readLegal(env: Record<string, string | undefined>): Legal {
  const blank = (k: LegalVar) => !env[k]?.trim();
  if (env.VERCEL_ENV === "production") {
    const missing = LEGAL_VARS.filter(blank);
    if (missing.length > 0) {
      throw new Error(`Missing legal notice variables: ${missing.join(", ")}`);
    }
    return Object.fromEntries(LEGAL_VARS.map(k => [k, env[k]!.trim()])) as Legal;
  }
  return Object.fromEntries(
    LEGAL_VARS.map(k => [k, blank(k) ? EXAMPLES[k] : env[k]!.trim()]),
  ) as Legal;
}
