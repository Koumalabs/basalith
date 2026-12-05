import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { Count, Dot, Kbd, Pill, Tag } from "./Badge";
import { Callout, PageError, Skeleton } from "./Feedback";
import { CodeBlock, KeyValue, ProgressBar, Table, Td, Th } from "./Data";
import { Label } from "./Label";
import { Card, CardHeader, DangerZone, Empty, Fact } from "./Surface";
import { strokeOffenders } from "./guards";

describe("surfaces", () => {
  it("DangerZone: section heading of your choice (h2), red border", () => {
    render(<DangerZone titleAs="h2" title="Danger zone" description="Permanent" action={<button>Delete</button>} />);
    const h = screen.getByRole("heading", { level: 2, name: "Danger zone" });
    expect(h.closest(".border-err-line")).not.toBeNull();
  });

  it("CardHeader: title in h2 with id (titleAs), a single weight (board .card-h .t)", () => {
    render(<CardHeader titleAs="h2" id="sec-t" title="Resources" actions="every 5 s" />);
    const h = screen.getByRole("heading", { level: 2, name: "Resources" });
    expect(h).toHaveAttribute("id", "sec-t");
    expect(h).toHaveClass("m-0", "font-medium");
    expect(h).not.toHaveClass("font-semibold");
    expect(screen.getByText("every 5 s")).toHaveClass("ml-auto", "text-t3");
    render(<CardHeader title="Default" />);
    expect(screen.getByText("Default").tagName).toBe("SPAN");
  });

  it("Label as h2: a heading in the label style", () => {
    render(<Label as="h2">History</Label>);
    const h = screen.getByRole("heading", { level: 2, name: "History" });
    expect(h).toHaveClass("text-[12px]", "block");
    expect(h).not.toHaveClass("font-mono", "uppercase");
  });

  it("Label as th stays a cell", () => {
    render(
      <table>
        <thead>
          <tr>
            <Label as="th">Name</Label>
          </tr>
        </thead>
      </table>,
    );
    expect(screen.getByRole("columnheader", { name: "Name" }).className).not.toMatch(/(^|\s)block(\s|$)/);
    render(<Label>Label</Label>);
    expect(screen.getByText("Label").className).toMatch(/(^|\s)block(\s|$)/);
  });

  it("Fact: attributes passed through, amber tile", () => {
    render(<Fact icon={<svg />} label="Backup" value="yesterday" tone="warn" data-tile="" data-state="alert" />);
    const fact = screen.getByText("Backup").closest("[data-tile]") as HTMLElement;
    expect(fact).toHaveAttribute("data-state", "alert");
    const tile = fact.querySelector("[aria-hidden='true']") as HTMLElement;
    expect(tile.className).toContain("bg-warn-soft");
    expect(tile.className).toContain("text-warn");
    // Flat tint (taken from styles.test "alert tile"): no gradient.
    expect(fact.outerHTML).not.toMatch(/gradient|bg-linear|bg-radial|bg-conic/);
  });

  it("Pill requires a tone", () => {
    for (const tone of ["ok", "warn", "err", "mute"] as const) {
      const { unmount } = render(<Pill tone={tone}>x{tone}</Pill>);
      expect(screen.getByText("x" + tone).className).toMatch(/bg-(brand|warn|err)-soft|bg-surface-2/);
      // The tone is also readable as an attribute, for the page tests.
      expect(screen.getByText("x" + tone)).toHaveAttribute("data-tone", tone);
      unmount();
    }
  });

  it("Labeled Dot", () => {
    render(<Dot tone="err" label="down" />);
    expect(screen.getByRole("img", { name: "down" })).toBeInTheDocument();
  });

  it("ProgressBar", () => {
    render(<ProgressBar value={82} max={100} tone="warn" />);
    const bar = screen.getByRole("progressbar");
    expect(bar).toHaveAttribute("aria-valuenow", "82");
    expect(bar).toHaveAttribute("aria-valuemax", "100");
  });

  it("Callout warn without a border", () => {
    render(<Callout tone="warn" title="Disk">detail</Callout>);
    const c = screen.getByText("Disk").closest("div[class*='bg-warn-soft']") as HTMLElement;
    expect(c.className).not.toContain("border-warn");
    expect(c.className).not.toMatch(/(^|\s)border(\s|$)/);
    expect(c).toHaveAttribute("data-tone", "warn");
    // The body is a block: it can hold a command (CodeBlock, a div).
    expect(screen.getByText("detail").tagName).toBe("DIV");
  });

  it("PageError is an alert", () => {
    render(<PageError>Failed</PageError>);
    expect(screen.getByRole("alert")).toHaveTextContent("Failed");
  });

  it("Table: scrolls in its own relative box, so a wide table never widens the page", () => {
    render(<Table aria-label="t"><tbody><tr><Td>a</Td></tr></tbody></Table>);
    const box = screen.getByRole("table", { name: "t" }).parentElement!;
    expect(box.className).toMatch(/(^|\s)overflow-x-auto(\s|$)/);
    expect(box.className).toMatch(/(^|\s)relative(\s|$)/);
  });

  // Owner feedback (2026-11-16): the hover on a row must be visible. A
  // table lives in a Card (surface fill): the hover takes surface-2.
  it("Table: row hover visible on a card (surface-2, not surface)", () => {
    const { container } = render(<Table><tbody><tr><Td>a</Td></tr></tbody></Table>);
    const cls = container.querySelector("table")!.className;
    expect(cls).toContain("[&_tbody_tr:hover_td]:bg-surface-2");
    expect(cls).not.toMatch(/hover_td\]:bg-surface(\s|$)/);
  });

  it("Table: numeric aligns right", () => {
    render(
      <Table>
        <thead>
          <tr><Th numeric>Calls</Th></tr>
        </thead>
        <tbody>
          <tr><Td numeric>12</Td></tr>
        </tbody>
      </Table>,
    );
    expect(screen.getByRole("columnheader").className).toContain("text-right");
    expect(screen.getByRole("cell").className).toContain("tabular-nums");
  });

  it("KeyValue, Empty, Fact, DangerZone, Skeleton, Count, Kbd, Tag", () => {
    render(
      <>
        <KeyValue rows={[{ k: "Host", v: "db.local", action: <button>Copy</button> }]} />
        <Empty title="Nothing" description="Empty" dotted />
        <Fact icon={<svg />} label="Status" value="Healthy" />
        <DangerZone title="Delete" description="Permanent" action={<button>Go</button>} />
        <Skeleton className="w-1/2" />
        <Count>3</Count>
        <Kbd>K</Kbd>
        <Tag tone="new">new</Tag>
        <Card interactive tone="danger">c</Card>
      </>,
    );
    expect(screen.getByText("Host")).toBeInTheDocument();
    expect(screen.getByText("Nothing")).toBeInTheDocument();
    expect(screen.getByText("Nothing").closest("div[class*='border-dashed']")!.className).toContain("border-line-3");
    expect(screen.getByText("Delete")).toBeInTheDocument();
  });

  it("CodeBlock copies through a named button", () => {
    render(<CodeBlock code="select 1" header="SQL" />);
    expect(screen.getByText("select 1")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy" })).toBeInTheDocument();
  });

  // Finding from task 4: the cut value is readable in full on hover, with an ellipsis.
  it("KeyValue: value cut with an ellipsis from sm, wrapped on narrow screens, readable in full (title)", () => {
    render(<KeyValue rows={[{ k: "Host", v: "db.example.com", action: <button>Copy</button> }, { k: "Port", v: <b>6432</b> }]} />);
    const v = screen.getByText("db.example.com");
    expect(v).toHaveClass("sm:truncate", "[overflow-wrap:anywhere]");
    expect(v).not.toHaveClass("truncate");
    expect(v).toHaveAttribute("title", "db.example.com");
    // The cell (flex) cuts nothing: the inner element carries the ellipsis.
    expect(v.parentElement).toHaveClass("min-w-0");
    // A value that is not text has no title; a number has one.
    expect(screen.getByText("6432").closest("[title]")).toBeNull();
    render(<KeyValue rows={[{ k: "Rows", v: 1250 }]} />);
    expect(screen.getByText("1250")).toHaveAttribute("title", "1250");
  });

  // Finding from task 4: without a header, the button covered the first line.
  // Owner feedback (2026-11-16): the button above the code shifted the
  // command. It is on the same line, on the right, never covering it.
  it("CodeBlock without a header: the button to the right of the code, on the same row", () => {
    const { container } = render(<CodeBlock code="select 1" />);
    const button = screen.getByRole("button", { name: "Copy" });
    const pre = container.querySelector("pre")!;
    expect(pre.compareDocumentPosition(button) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(pre.contains(button)).toBe(false);
    const row = pre.parentElement!;
    expect(row.contains(button)).toBe(true);
    expect(row.className).toMatch(/\bflex\b/);
    expect(pre.className).toMatch(/\bflex-1\b/);
    expect(pre.className).toMatch(/\bmin-w-0\b/);
    for (let el: HTMLElement | null = button; el && el !== container; el = el.parentElement) {
      expect(el.className).not.toMatch(/\babsolute\b/);
    }
  });

  it("CodeBlock: content rendered by the caller, copy button supplied, copy of the raw text", () => {
    render(<CodeBlock code="A=1" copy={<button>Copy A</button>}><span className="tok">A</span>=1</CodeBlock>);
    expect(screen.getByRole("button", { name: "Copy A" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Copy" })).toBeNull();
    expect(screen.getByText("A")).toHaveClass("tok");
  });

  it("Label: id passed through (aria-labelledby)", () => {
    render(<Label id="lab-x">ORM</Label>);
    expect(screen.getByText("ORM")).toHaveAttribute("id", "lab-x");
  });

  it("no colored stroke outside focus", () => {
    const { container } = render(
      <>
        <Callout tone="err">e</Callout>
        <Callout tone="ok">o</Callout>
        <Callout tone="info">i</Callout>
        <Pill tone="warn">w</Pill>
        <Card tone="danger">d</Card>
        <ProgressBar value={1} max={2} tone="err" />
      </>,
    );
    const all = Array.from(container.querySelectorAll("*")).map((e) => e.getAttribute("class") ?? "").join(" ");
    // Only the danger card carries an err-line border (danger zone, not an active state).
    expect(strokeOffenders(all).filter((c) => c !== "border-err-line")).toEqual([]);
  });
});
