export const SITE_DOMAIN = "basalith.dev";
export const INSTALL_COMMAND = `curl -fsSL https://${SITE_DOMAIN}/install.sh | sh`;
// Installs the Basalith skills (../skills) in a coding agent.
export const AGENT_COMMAND = "npx skills add Koumalabs/basalith";
export const REPO_URL = "https://github.com/Koumalabs/basalith";
export const DOCS_URL = "/docs/";
// The console demo (web/vite.demo.config.ts), built into public/demo/.
export const DEMO_URL = "/demo/";
export const SECURITY_URL = `${REPO_URL}/blob/main/SECURITY.md`;
export const INSTALL_SCRIPT_URL = `${REPO_URL}/releases/latest/download/install.sh`;
// True since launch: no noindex, and every page carries its canonical link.
export const LAUNCHED = true;
