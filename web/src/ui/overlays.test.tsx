import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { strokeOffenders } from "./guards";
import { MENU_ACTIVE_CLASSES as MENU_ACTIVE, Dialog, FileTab, FileTabs, Menu, Pagination, Sheet, Steps, Tabs, Tooltip } from "./index";
import { ACTIVE_CLASSES as TABS_ACTIVE } from "./Tabs";

describe("menu on the keyboard", () => {
  it("opens, moves down, skips disabled items, Escape returns the focus", async () => {
    const user = userEvent.setup();
    render(
      <Menu
        label="Actions"
        trigger="Open"
        items={[
          { label: "Un", onSelect: () => {} },
          { heading: "Group" },
          { label: "Two", onSelect: () => {}, disabled: true },
          { separator: true },
          { label: "Trois", onSelect: () => {} },
        ]}
      />,
    );
    const toggle = screen.getByRole("button", { name: "Actions" });
    await user.click(toggle);
    expect(screen.getByRole("menuitem", { name: "Un" })).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Trois" })).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Un" })).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).toBeNull();
    expect(toggle).toHaveFocus();
  });
});

describe("dialog without showModal", () => {
  it("shows under jsdom and cancel calls onClose", () => {
    const onClose = vi.fn();
    render(
      <Dialog open onClose={onClose} title="Titre">
        <p>Content</p>
      </Dialog>,
    );
    expect(screen.getByText("Content")).toBeInTheDocument();
    fireEvent(document.querySelector("dialog")!, new Event("cancel", { cancelable: true }));
    expect(onClose).toHaveBeenCalled();
  });
  it("the description describes the window", () => {
    render(
      <Dialog open onClose={() => {}} title="Title" description="What will happen.">
        <p>Content</p>
      </Dialog>,
    );
    expect(screen.getByRole("dialog", { name: "Title" })).toHaveAccessibleDescription("What will happen.");
  });
  it("closeDisabled disables the close button", () => {
    render(
      <Dialog open onClose={() => {}} title="Titre" closeDisabled>
        <p>Content</p>
      </Dialog>,
    );
    expect(screen.getByRole("button", { name: "Close" })).toBeDisabled();
  });
  it("closeDisabled also blocks Escape (cancel prevented, onClose not called), like Sheet", () => {
    const onClose = vi.fn();
    const { rerender } = render(
      <Dialog open onClose={onClose} title="Titre">
        <p>Content</p>
      </Dialog>,
    );
    // The current value counts, not the one from the first render.
    rerender(
      <Dialog open onClose={onClose} title="Titre" closeDisabled>
        <p>Content</p>
      </Dialog>,
    );
    const ev = new Event("cancel", { cancelable: true });
    fireEvent(document.querySelector("dialog")!, ev);
    expect(ev.defaultPrevented).toBe(true);
    expect(onClose).not.toHaveBeenCalled();
    rerender(
      <Dialog open onClose={onClose} title="Titre">
        <p>Content</p>
      </Dialog>,
    );
    fireEvent(document.querySelector("dialog")!, new Event("cancel", { cancelable: true }));
    expect(onClose).toHaveBeenCalledOnce();
  });
  it("renders nothing when closed", () => {
    render(
      <Dialog open={false} onClose={() => {}} title="Titre">
        <p>Content</p>
      </Dialog>,
    );
    expect(screen.queryByText("Content")).toBeNull();
  });
});

describe("sheet Escape", () => {
  it("Escape calls onClose", async () => {
    const onClose = vi.fn();
    render(
      <Sheet open onClose={onClose} title="Panel">
        <button>Inside</button>
      </Sheet>,
    );
    await userEvent.setup().keyboard("{Escape}");
    expect(onClose).toHaveBeenCalled();
  });
});

describe("modal sheet: overlay and footer", () => {
  it("a click on the overlay closes; not with closeDisabled; a click inside the panel does not close", async () => {
    const onClose = vi.fn();
    const user = userEvent.setup();
    const { container, rerender } = render(
      <Sheet open onClose={onClose} title="T" footer={<button>OK</button>}>
        <p>Body</p>
      </Sheet>,
    );
    const veil = container.ownerDocument.querySelector<HTMLElement>("[data-veil]")!;
    expect(veil).toHaveClass("bg-veil");
    expect(veil).toHaveAttribute("aria-hidden", "true");
    // The overlay is next to the panel, not around it: a drag from the panel to the overlay does not close.
    expect(veil.contains(screen.getByRole("dialog"))).toBe(false);
    await user.click(screen.getByText("Body"));
    expect(onClose).not.toHaveBeenCalled();
    await user.click(veil);
    expect(onClose).toHaveBeenCalledTimes(1);
    // Footer findable by the tests (and not a contentinfo landmark).
    const foot = screen.getByRole("dialog").querySelector("[data-sheet-foot]")!;
    expect(within(foot as HTMLElement).getByRole("button", { name: "OK" })).toBeInTheDocument();
    rerender(
      <Sheet open closeDisabled onClose={onClose} title="T">
        <p>Body</p>
      </Sheet>,
    );
    await user.click(container.ownerDocument.querySelector<HTMLElement>("[data-veil]")!);
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});

describe("tabs on the keyboard", () => {
  it("Home and End go to the first and the last tab", async () => {
    function T() {
      const [v, setV] = useState("b");
      return <Tabs aria-label="Vues" value={v} onChange={setV} items={[{ id: "a", label: "A" }, { id: "b", label: "B" }, { id: "c", label: "C" }]} />;
    }
    const user = userEvent.setup();
    render(<T />);
    screen.getByRole("tab", { name: "B" }).focus();
    await user.keyboard("{End}");
    expect(screen.getByRole("tab", { name: "C" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: "C" })).toHaveFocus();
    await user.keyboard("{Home}");
    expect(screen.getByRole("tab", { name: "A" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: "A" })).toHaveFocus();
  });

  it("right arrow selects the next tab", async () => {
    function T() {
      const [v, setV] = useState("a");
      return (
        <Tabs
          aria-label="Vues"
          value={v}
          onChange={setV}
          items={[
            { id: "a", label: "A" },
            { id: "b", label: "B", count: 3 },
          ]}
        />
      );
    }
    const user = userEvent.setup();
    render(<T />);
    screen.getByRole("tab", { name: "A" }).focus();
    await user.keyboard("{ArrowRight}");
    expect(screen.getByRole("tab", { name: /B/ })).toHaveAttribute("aria-selected", "true");
  });
});

describe("Tabs: detail, idPrefix, controls", () => {
  it("secondary text, ids and aria-controls on the chosen tab only", () => {
    render(
      <Tabs
        aria-label="Results"
        value="b"
        onChange={() => {}}
        idPrefix="res"
        controls="res-panel"
        items={[
          { id: "a", label: "1. SELECT", detail: "2 rows" },
          { id: "b", label: "2. UPDATE", detail: "3 rows" },
        ]}
      />,
    );
    const [a, b] = screen.getAllByRole("tab");
    expect(a).toHaveAttribute("id", "res-a");
    expect(b).toHaveAttribute("id", "res-b");
    expect(a).toHaveTextContent("1. SELECT2 rows");
    expect(within(a).getByText("2 rows")).toHaveClass("text-t3", "text-[12px]");
    // Chosen tab (surface-3): detail in t2, t3 would not reach 4.5:1 there.
    expect(b).toHaveClass("group");
    expect(within(b).getByText("3 rows")).toHaveClass("group-aria-selected:text-t2");
    expect(b).toHaveAttribute("aria-controls", "res-panel");
    expect(a).not.toHaveAttribute("aria-controls");
  });
});

describe("navigation without a colored stroke", () => {
  it("no stroke in the active classes", () => {
    expect(strokeOffenders(MENU_ACTIVE)).toEqual([]);
    expect(strokeOffenders(TABS_ACTIVE)).toEqual([]);
  });
});

describe("steps, pagination, tooltip", () => {
  it("marks the current step", () => {
    render(<Steps steps={["A", "B", "C"]} current={1} />);
    expect(screen.getByText("B").closest("li")).toHaveAttribute("aria-current", "step");
  });
  it("named steps, state spelled out", () => {
    render(<Steps steps={["A", "B", "C"]} current={1} aria-label="Steps" />);
    const items = within(screen.getByRole("list", { name: "Steps" })).getAllByRole("listitem");
    expect(items[0]).toHaveTextContent("A (done)");
    expect(items[1]).toHaveTextContent("B (current)");
    expect(items[2]).toHaveTextContent(/^3C$/);
  });
  it("pagination", async () => {
    const onPage = vi.fn();
    render(<Pagination page={2} pages={5} onPage={onPage} />);
    await userEvent.setup().click(screen.getByRole("button", { name: "Next page" }));
    expect(onPage).toHaveBeenCalledWith(3);
  });
  it("pagination count: 0 rows, 1 row, 2 rows", () => {
    const { rerender } = render(<Pagination page={1} pages={1} onPage={() => {}} total={0} />);
    expect(screen.getByText("0 rows")).toBeInTheDocument();
    rerender(<Pagination page={1} pages={1} onPage={() => {}} total={1} />);
    expect(screen.getByText("1 row")).toBeInTheDocument();
    rerender(<Pagination page={1} pages={1} onPage={() => {}} total={2} />);
    expect(screen.getByText("2 rows")).toBeInTheDocument();
    rerender(<Pagination page={1} pages={1} onPage={() => {}} total={1234567} />);
    expect(screen.getByText("1,234,567 rows")).toBeInTheDocument();
  });
  it("pagination labels", () => {
    render(<Pagination page={2} pages={5} onPage={() => {}} pageSize={25} onPageSize={() => {}} />);
    expect(screen.getByText("Per page")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous page" })).toBeInTheDocument();
  });
  it("tooltip gives title and accessible name", () => {
    render(
      <Tooltip label="Help">
        <button>?</button>
      </Tooltip>,
    );
    expect(screen.getByTitle("Help")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Help" })).toBeInTheDocument();
  });
});

describe("focus return", () => {
  function Host({ kind }: { kind: "dialog" | "sheet" }) {
    const [open, setOpen] = useState(false);
    const close = () => setOpen(false);
    return (
      <>
        <button onClick={() => setOpen(true)}>Open</button>
        {kind === "dialog" ? (
          <Dialog open={open} onClose={close} title="T">
            <p>x</p>
          </Dialog>
        ) : (
          <Sheet open={open} onClose={close} title="T">
            <p>x</p>
          </Sheet>
        )}
      </>
    );
  }
  it.each(["dialog", "sheet"] as const)("%s returns the focus to the opener", async (kind) => {
    const user = userEvent.setup();
    render(<Host kind={kind} />);
    const opener = screen.getByRole("button", { name: "Open" });
    await user.click(opener);
    expect(screen.getByText("x")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByText("x")).toBeNull();
    expect(opener).toHaveFocus();
  });
  it("dialog: cancel closes and returns the focus", async () => {
    const user = userEvent.setup();
    render(<Host kind="dialog" />);
    const opener = screen.getByRole("button", { name: "Open" });
    await user.click(opener);
    fireEvent(document.querySelector("dialog")!, new Event("cancel", { cancelable: true }));
    expect(screen.queryByText("x")).toBeNull();
    expect(opener).toHaveFocus();
  });
});

describe("focus stable across parent re-renders", () => {
  it("a field in the panel keeps the focus while typing", async () => {
    function Host() {
      const [v, setV] = useState("");
      const [open, setOpen] = useState(false);
      return (
        <>
          <button onClick={() => setOpen(true)}>Open</button>
          <Sheet open={open} onClose={() => setOpen(false)} title="T">
            <input aria-label="Field" value={v} onChange={(e) => setV(e.target.value)} />
          </Sheet>
        </>
      );
    }
    const user = userEvent.setup();
    render(<Host />);
    await user.click(screen.getByRole("button", { name: "Open" }));
    const input = screen.getByRole("textbox", { name: "Field" });
    await user.click(input);
    await user.keyboard("abcd");
    expect(input).toHaveFocus();
    expect(input).toHaveValue("abcd");
  });
});

describe("FileTabs", () => {
  function Bar({ onClose = () => {} }: { onClose?: (n: string) => void }) {
    const [on, setOn] = useState("b");
    return (
      <FileTabs aria-label="Files">
        {["a", "b", "c"].map((n) => (
          <FileTab key={n} active={n === on} preview={n === "c"} label={n} onSelect={() => setOn(n)} onClose={() => onClose(n)} closeLabel={`Close ${n}`} />
        ))}
      </FileTabs>
    );
  }
  it("arrows, Home and End move the focus without changing tab; roving tabindex", async () => {
    const user = userEvent.setup();
    render(<Bar />);
    const tabs = screen.getAllByRole("tab");
    expect(screen.getByRole("tablist", { name: "Files" })).toBeInTheDocument();
    expect(tabs.map((t) => t.getAttribute("tabindex"))).toEqual(["-1", "0", "-1"]);
    tabs[1].focus();
    await user.keyboard("{ArrowRight}");
    expect(tabs[2]).toHaveFocus();
    await user.keyboard("{ArrowRight}");
    expect(tabs[0]).toHaveFocus();
    await user.keyboard("{End}");
    expect(tabs[2]).toHaveFocus();
    await user.keyboard("{Home}");
    expect(tabs[0]).toHaveFocus();
    await user.keyboard("{ArrowLeft}");
    expect(tabs[2]).toHaveFocus();
    expect(tabs[1]).toHaveAttribute("aria-selected", "true");
    await user.keyboard("{Enter}");
    expect(tabs[2]).toHaveAttribute("aria-selected", "true");
  });
  it("Delete closes; the close button is outside the tab list for accessibility; preview in italics", async () => {
    const onClose = vi.fn();
    const user = userEvent.setup();
    render(<Bar onClose={onClose} />);
    const list = screen.getByRole("tablist");
    expect(within(list).queryAllByRole("button")).toHaveLength(0);
    const [a, , c] = screen.getAllByRole("tab");
    expect(a).toHaveAttribute("aria-keyshortcuts", "Delete");
    expect(c).toHaveAttribute("data-preview", "true");
    expect(c).toHaveClass("italic");
    a.focus();
    await user.keyboard("{Delete}");
    expect(onClose).toHaveBeenCalledWith("a");
    await user.click(list.querySelector<HTMLElement>('[title="Close b"]')!);
    expect(onClose).toHaveBeenCalledWith("b");
  });
  it("active tab: fill, no colored stroke", () => {
    render(<Bar />);
    const on = screen.getAllByRole("tab")[1];
    for (const el of [on, on.parentElement!]) expect(strokeOffenders(el.className)).toEqual([]);
  });
});

describe("Non-modal Sheet", () => {
  it("aside without overlay; Escape only from inside the panel; disableable close button", async () => {
    const onClose = vi.fn();
    const user = userEvent.setup();
    const { container, rerender } = render(
      <>
        <button>Outside</button>
        <Sheet open modal={false} onClose={onClose} title="Row" meta="Read only.">
          <input aria-label="Field" />
        </Sheet>
      </>,
    );
    const dlg = screen.getByRole("dialog", { name: "Row" });
    expect(dlg.tagName).toBe("ASIDE");
    expect(dlg).toHaveAttribute("aria-modal", "false");
    expect(container.querySelector(".bg-veil")).toBeNull();
    // No focus stealing on open.
    expect(dlg).not.toHaveFocus();
    screen.getByRole("button", { name: "Outside" }).focus();
    await user.keyboard("{Escape}");
    expect(onClose).not.toHaveBeenCalled();
    // Tab is not trapped: from the last element of the panel, the focus leaves it.
    const close = within(dlg).getByRole("button", { name: "Close" });
    const last = screen.getByRole("textbox", { name: "Field" });
    expect(close.compareDocumentPosition(last) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    last.focus();
    await user.tab();
    expect(dlg.contains(document.activeElement)).toBe(false);
    last.focus();
    await user.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalledTimes(1);
    rerender(
      <Sheet open modal={false} closeDisabled onClose={onClose} title="Row">
        <input aria-label="Field" />
      </Sheet>,
    );
    expect(screen.getByRole("button", { name: "Close" })).toBeDisabled();
    screen.getByRole("textbox", { name: "Field" }).focus();
    await user.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalledTimes(1);
  });
  it("long title: cut, the close button stays visible", () => {
    render(
      <Sheet open modal={false} onClose={() => {}} title={"Row of " + "a_table_with_a_very_long_name".repeat(6)}>
        <p>x</p>
      </Sheet>,
    );
    const dlg = screen.getByRole("dialog");
    const title = document.getElementById(dlg.getAttribute("aria-labelledby")!)!;
    expect(title).toHaveClass("min-w-0", "truncate");
    // Panel title: an h2 (like the header of the old Connect).
    expect(title.tagName).toBe("H2");
    expect(within(dlg).getByRole("heading", { level: 2 })).toBe(title);
    expect(title).not.toHaveClass("shrink-0");
    expect(within(dlg).getByRole("button", { name: "Close" })).toHaveClass("shrink-0");
  });

  it("modal: closeDisabled also blocks Escape", async () => {
    const onClose = vi.fn();
    render(
      <Sheet open closeDisabled onClose={onClose} title="T">
        <p>x</p>
      </Sheet>,
    );
    await userEvent.setup().keyboard("{Escape}");
    expect(onClose).not.toHaveBeenCalled();
  });
  it("onSubmit: header, body and footer in the same form", async () => {
    const onSubmit = vi.fn((e: { preventDefault(): void }) => e.preventDefault());
    const user = userEvent.setup();
    render(
      <Sheet open modal={false} onClose={() => {}} title="T" onSubmit={onSubmit} footer={<button type="submit">OK</button>}>
        <input aria-label="Field" />
      </Sheet>,
    );
    await user.click(screen.getByRole("button", { name: "OK" }));
    expect(onSubmit).toHaveBeenCalledOnce();
  });
});

describe("Sheet: props", () => {
  it("width: 440 px by default, 880 px in `wide`, full width under 720 px", () => {
    const { rerender } = render(<Sheet open onClose={() => {}} title="T"><p>x</p></Sheet>);
    expect(screen.getByRole("dialog", { name: "T" })).toHaveClass("w-[440px]");
    rerender(<Sheet open onClose={() => {}} title="T" wide><p>x</p></Sheet>);
    const d = screen.getByRole("dialog", { name: "T" });
    expect(d).toHaveClass("w-[880px]", "max-[720px]:w-full");
    expect(d).not.toHaveClass("w-[440px]");
  });

  it("no `side` prop anymore (the panel is always on the right)", () => {
    // Checked by tsc (npm run build): `side` is no longer accepted.
    const el = (
      // @ts-expect-error side no longer exists
      <Sheet open onClose={() => {}} title="T" side="right">
        <p>x</p>
      </Sheet>
    );
    expect(el).toBeTruthy();
  });
});

describe("Modal Sheet: global shortcuts", () => {
  it("open, ⌘K and Ctrl K do not reach the document listeners; closed, they do; ⌘C goes through", async () => {
    const seen = vi.fn();
    const onKey = (e: KeyboardEvent) => seen(`${e.metaKey ? "Meta+" : ""}${e.ctrlKey ? "Ctrl+" : ""}${e.key}`);
    document.addEventListener("keydown", onKey);
    const user = userEvent.setup();
    const { rerender } = render(
      <Sheet open onClose={() => {}} title="T">
        <input aria-label="Field" />
      </Sheet>,
    );
    await user.keyboard("{Meta>}k{/Meta}");
    await user.keyboard("{Control>}K{/Control}");
    expect(seen.mock.calls.flat().filter((k) => /\+k$/i.test(k))).toEqual([]);
    // The other gestures (copy…) are not stopped.
    await user.keyboard("{Meta>}c{/Meta}");
    expect(seen).toHaveBeenCalledWith("Meta+c");
    // Non-modal: the page next to it keeps its shortcuts.
    seen.mockClear();
    rerender(
      <Sheet open modal={false} onClose={() => {}} title="T">
        <input aria-label="Field" />
      </Sheet>,
    );
    await user.keyboard("{Meta>}k{/Meta}");
    expect(seen).toHaveBeenCalledWith("Meta+k");
    seen.mockClear();
    rerender(
      <Sheet open={false} onClose={() => {}} title="T">
        <input aria-label="Field" />
      </Sheet>,
    );
    await user.keyboard("{Control>}k{/Control}");
    expect(seen).toHaveBeenCalledWith("Ctrl+k");
    document.removeEventListener("keydown", onKey);
  });
});

describe("modal Sheet: Tab outside its remit", () => {
  it("Tab in a <dialog> opened on top, or already handled: the panel does not take the focus back", () => {
    render(
      <>
        <Sheet open onClose={() => {}} title="T">
          <input aria-label="Field" />
        </Sheet>
        <dialog open>
          <button>In the window</button>
        </dialog>
      </>,
    );
    const btn = screen.getByRole("button", { name: "In the window" });
    btn.focus();
    expect(fireEvent.keyDown(btn, { key: "Tab" })).toBe(true);
    expect(btn).toHaveFocus();
    // Another handler has already taken this Tab.
    const outside = document.createElement("button");
    document.body.append(outside);
    outside.focus();
    const ev = new KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true });
    ev.preventDefault();
    outside.dispatchEvent(ev);
    expect(outside).toHaveFocus();
    outside.remove();
  });
});
