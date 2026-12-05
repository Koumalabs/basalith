import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import Indexes from "./Indexes";
import { legacyClasses } from "../../testkit/legacy";
import type { DbStructure } from "../../api-types";

const data: DbStructure = {
  kind: "table",
  constraints: [],
  columns: [],
  primaryKey: ["id"],
  foreignKeys: [],
  checks: [],
  indexes: [
    { name: "t_pkey", definition: "CREATE UNIQUE INDEX t_pkey ON public.t USING btree (id)", unique: true, primary: true, sizeBytes: 16384, scans: 0, backsConstraint: false },
    { name: "t_nom_idx", definition: "CREATE INDEX t_nom_idx ON public.t USING btree (nom)", unique: false, primary: false, sizeBytes: 8192, scans: 0, backsConstraint: false },
    { name: "t_mail_key", definition: "CREATE UNIQUE INDEX t_mail_key ON public.t USING btree (mail)", unique: true, primary: false, sizeBytes: 8192, scans: 1234, backsConstraint: true },
  ],
};
const state = { data, error: null, reload: () => {} };

afterEach(() => vi.unstubAllGlobals());

describe("Indexes", () => {
  it("unused index is flagged", () => {
    render(<Indexes state={state} />);
    const unused = screen.getByText("t_nom_idx").closest("tr")!;
    expect(within(unused).getByText("never used since the statistics were last reset")).toBeInTheDocument();
    // Primary with 0 reads and a used index: no mention.
    expect(within(screen.getByText("t_pkey").closest("tr")!).queryByText(/never used/)).not.toBeInTheDocument();
    expect(within(screen.getByText("t_mail_key").closest("tr")!).queryByText(/never used/)).not.toBeInTheDocument();
    expect(screen.getAllByText(/never used/)).toHaveLength(1);
    expect(within(screen.getByText("t_mail_key").closest("tr")!).getByText(/1,234/)).toBeInTheDocument();
    expect(within(screen.getByText("t_pkey").closest("tr")!).getByText("primary")).toBeInTheDocument();
  });

  it("Copy SQL copies the definitions", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    const user = userEvent.setup();
    render(<Indexes state={state} />);
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    await user.click(screen.getByRole("button", { name: "Copy SQL" }));
    expect(writeText).toHaveBeenCalledWith(data.indexes.map((i) => `${i.definition};`).join("\n"));
  });

  it("no class from styles.css", async () => {
    const { container, unmount } = render(<Indexes state={{ ...state, error: "Slow." }} />);
    expect(await legacyClasses(container)).toEqual([]);
    unmount();
    const r = render(<Indexes state={{ data: null, error: "Boom", reload: () => {} }} />);
    expect(await legacyClasses(r.container)).toEqual([]);
  });

  it("every column has a name", () => {
    render(<Indexes state={state} />);
    expect(screen.getByRole("columnheader", { name: "Note" })).toBeInTheDocument();
    expect(screen.getByRole("table", { name: "Indexes" })).toBeInTheDocument();
  });

  it("copy failure is said", async () => {
    const user = userEvent.setup();
    render(<Indexes state={state} />);
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: undefined });
    await user.click(screen.getByRole("button", { name: "Copy SQL" }));
    expect(await screen.findByText(/Copy failed/)).toBeInTheDocument();
  });
});
