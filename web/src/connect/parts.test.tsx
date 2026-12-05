import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { legacyClasses } from "../testkit/legacy";
import { ConnVariables, DirectView, OrmGuideView, Step } from "./parts";
import { ormGuide } from "../snippets";
import type { Connection } from "../api-types";

const PW = "k7QzS3cret9xLw";
const HOST = "db.example.com";
const withPw: Connection = {
  databaseUrl: `postgresql://monapp:${PW}@${HOST}:6432/monapp?sslmode=verify-full`,
  directUrl: `postgresql://monapp:${PW}@${HOST}:6432/monapp_migrate?sslmode=verify-full`,
  passwordShown: true,
};

// The parent holds the "shown" state, like step 3 of New database.
function Vars({ connection }: { connection: Connection }) {
  const [shown, setShown] = useState(false);
  return <ConnVariables connection={connection} shown={shown} onToggleShown={() => setShown((s) => !s)} />;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("ConnVariables", () => {
  it("masks the password by default, shows it after the button", async () => {
    const user = userEvent.setup();
    render(<Vars connection={withPw} />);
    expect(screen.getByRole("group", { name: "DATABASE_URL" })).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "DIRECT_URL" })).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(PW);
    expect(screen.getByRole("button", { name: "Copy both in .env format" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Show the password" }));
    expect(within(screen.getByRole("group", { name: "DATABASE_URL" })).getByText(PW)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Hide the password" }));
    expect(document.body.textContent).not.toContain(PW);
  });
});

describe("OrmGuideView", () => {
  it("prisma7: install, the three files and prisma migrate deploy", async () => {
    const user = userEvent.setup();
    render(<OrmGuideView orm="prisma7" connection={withPw} />);
    const files = ormGuide("prisma7").files.map((f) => f.file);
    expect(files).toHaveLength(3);
    const tabs = within(screen.getByRole("tablist", { name: "Files" })).getAllByRole("tab");
    expect(tabs.map((t) => t.textContent)).toEqual(files);
    for (const c of ormGuide("prisma7").install) expect(screen.getByText(c)).toBeInTheDocument();
    expect(screen.getByText("prisma migrate deploy")).toBeInTheDocument();
    expect(document.body.textContent).toContain("run it against a local Postgres");
    // Password masked in the .env of step 2.
    expect(document.body.textContent).not.toContain(PW);
    await user.click(screen.getByRole("tab", { name: "lib/db.ts" }));
    expect(screen.getByRole("tab", { name: "lib/db.ts" })).toHaveAttribute("aria-selected", "true");
  });

  it("drizzle: its two files, without the Prisma note", () => {
    render(<OrmGuideView orm="drizzle" connection={withPw} />);
    const files = ormGuide("drizzle").files.map((f) => f.file);
    expect(files).toHaveLength(2);
    const tabs = within(screen.getByRole("tablist", { name: "Files" })).getAllByRole("tab");
    expect(tabs.map((t) => t.textContent)).toEqual(files);
    expect(screen.queryByText("prisma migrate deploy")).not.toBeInTheDocument();
  });

  it("changing the ORM goes back to the first file", async () => {
    const user = userEvent.setup();
    const { rerender } = render(<OrmGuideView orm="prisma7" connection={withPw} />);
    await user.click(screen.getByRole("tab", { name: "lib/db.ts" }));
    rerender(<OrmGuideView orm="drizzle" connection={withPw} />);
    expect(screen.getByRole("tab", { name: "drizzle.config.ts" })).toHaveAttribute("aria-selected", "true");
  });
});

describe("DirectView", () => {
  it("shows the host and psql without a password", () => {
    render(<DirectView connection={withPw} />);
    const table = screen.getByRole("table", { name: "Connection parameters" });
    expect(within(table).getByText(HOST)).toBeInTheDocument();
    const psql = screen.getByRole("region", { name: "psql" });
    expect(psql.textContent).toContain(`psql "postgresql://monapp@${HOST}:6432/monapp`);
    expect(document.body.textContent).not.toContain(PW);
  });
});

describe("Step", () => {
  it("number, title, text and content", () => {
    render(<ol><Step n={2} title="Configure" text="The text.">content</Step></ol>);
    expect(screen.getByRole("heading", { name: "Configure" })).toBeInTheDocument();
    expect(screen.getByText("The text.")).toBeInTheDocument();
    expect(screen.getByText("content")).toBeInTheDocument();
  });
});

describe("design system", () => {
  it("variables, guide and parameters: no styles.css class (highlighting excepted)", async () => {
    const { container } = render(
      <>
        <Vars connection={withPw} />
        <OrmGuideView orm="prisma7" connection={withPw} />
        <DirectView connection={withPw} />
      </>,
    );
    expect(await legacyClasses(container)).toEqual([]);
    // The URL pieces keep their highlighting classes (moved to index.css).
    expect(container.querySelector(".u-host")).not.toBeNull();
  });

  it("step: number on a neutral fill, content under the title", () => {
    render(<ol><Step n={2} title="Configure" text="The text.">content</Step></ol>);
    const li = screen.getByRole("listitem");
    expect(li.querySelector("[data-step-num]")).toHaveTextContent("2");
    expect(li.querySelector("[data-step-num]")).toHaveAttribute("aria-hidden", "true");
  });
});

// In transaction mode (or unknown), DATABASE_URL does not keep the session:
// a folded block says what needs DIRECT_URL. In session mode, everything works.
describe("pool mode", () => {
  const limits = () => screen.queryByRole("group", { name: "What DATABASE_URL does not keep between transactions" });

  it("transaction: the tag says it, the folded block lists what needs DIRECT_URL", async () => {
    const user = userEvent.setup();
    render(<DirectView connection={{ ...withPw, mode: "transaction" }} />);
    const block = limits();
    expect(block).not.toBeNull();
    expect(block).not.toHaveAttribute("open");
    expect(block!.textContent).toContain("Most apps need nothing more. Four uses need DIRECT_URL.");
    await user.click(screen.getByText("What DATABASE_URL does not keep between transactions"));
    expect(block).toHaveAttribute("open");
    const items = within(block!).getAllByRole("listitem").map((li) => li.textContent);
    expect(items).toEqual([
      "SET outside a transactionSET LOCAL inside one, or the option in the URL",
      "LISTEN, to receive notificationssending with NOTIFY works",
      "session locks, pg_advisory_lockpg_advisory_xact_lock, released at the end of the transaction",
      "temporary tables after the transaction, WITH HOLD cursors, PREPARE written in SQLnothing in transaction mode",
    ]);
    expect(block!.textContent).toContain("Migration tools often take a session lock: run them on DIRECT_URL. A connection that listens can use DIRECT_URL too; it keeps its own Postgres connection, taken from the pool for as long as it stays open.");
  });

  it("unknown mode: as in transaction mode", () => {
    render(<><Vars connection={withPw} /><DirectView connection={withPw} /></>);
    expect(screen.getByRole("group", { name: "DATABASE_URL" }).textContent).toContain("your app · transaction mode");
    expect(limits()).not.toBeNull();
  });

  it("session: the tag says session mode, no block", () => {
    render(<><Vars connection={{ ...withPw, mode: "session" }} /><DirectView connection={{ ...withPw, mode: "session" }} /></>);
    expect(screen.getByRole("group", { name: "DATABASE_URL" }).textContent).toContain("your app · session mode");
    expect(screen.getByRole("group", { name: "DATABASE_URL" }).textContent).not.toContain("transaction");
    expect(limits()).toBeNull();
  });
});

describe("self-signed server", () => {
  const ip = "203.0.113.7";
  const c = {
    databaseUrl: `postgresql://monapp:PASSWORD@${ip}:6432/monapp?sslmode=require`,
    directUrl: `postgresql://monapp:PASSWORD@${ip}:6432/monapp_migrate?sslmode=require`,
    passwordShown: false,
  };
  it("Prisma 7 and Drizzle env: no-verify on both URLs; Prisma 6: require", () => {
    const { rerender } = render(<OrmGuideView orm="prisma7" connection={c} certMode="selfsigned" />);
    expect(document.body.textContent).toContain("monapp?sslmode=no-verify");
    expect(document.body.textContent).toContain("monapp_migrate?sslmode=no-verify");
    expect(document.body.textContent).not.toContain("sslmode=require");
    rerender(<OrmGuideView orm="drizzle" connection={c} certMode="selfsigned" />);
    expect(document.body.textContent).toContain("monapp_migrate?sslmode=no-verify");
    rerender(<OrmGuideView orm="prisma6" connection={c} certMode="selfsigned" />);
    expect(document.body.textContent).toContain("monapp_migrate?sslmode=require");
    expect(document.body.textContent).not.toContain("no-verify");
  });
  it("Other: libpq URLs and the note line", () => {
    render(<ConnVariables connection={c} shown={false} certMode="selfsigned" />);
    expect(document.body.textContent).toContain("monapp?sslmode=require");
    expect(screen.getByText("Node.js (pg, Prisma 7, Drizzle): use sslmode=no-verify instead of sslmode=require.")).toBeInTheDocument();
  });
  it("another mode: no note, URLs unchanged", () => {
    render(<ConnVariables connection={c} shown={false} certMode="letsencrypt" />);
    expect(screen.queryByText(/use sslmode=no-verify/)).not.toBeInTheDocument();
  });
});
