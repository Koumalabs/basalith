// Test helper: classes of the old styles.css sheet (deleted in
// task 13) left on a render or in the source.

/**
 * All the classes of the old `styles.css`, as it was on `main` at the
 * start of the migration (1,377 lines), collected by the selector parser
 * that read the sheet. Frozen list: the sheet no longer exists.
 * Removed from the list, because still defined elsewhere: `sr-only` and `grow`
 * (Tailwind utilities), `tok-*`, `syn-*` and `u-*` (index.css). `x-errline`
 * stays in it: the editor's faulty line is now called `sql-errline`.
 * Also removed: `now`, which became the id of the "Now" section of Health.
 */
export const LEGACY_CLASSES: readonly string[] = [
  "acc-act", "acc-all", "acc-ask", "acc-choice", "acc-choices", "acc-cred", "acc-cred-help", "acc-cred-k",
  "acc-cred-v", "acc-danger", "acc-error", "acc-flags", "acc-flash", "acc-grid", "acc-intro", "acc-label",
  "acc-limit", "acc-menu-list", "acc-name", "acc-note", "acc-num", "acc-off", "acc-schema", "acc-schema-h",
  "acc-show", "acc-tbl", "acc-tname", "acc-warn-list", "acc-warns", "acc-warns-h", "acc-why", "account", "act",
  "actions", "active", "addr", "alert", "alerte", "alr-acts", "alr-body", "alr-ch", "alr-ch-h", "alr-check",
  "alr-chs", "alr-dlg-acts", "alr-f", "alr-form", "alr-form-acts", "alr-last", "alr-last-m", "alr-note",
  "alr-res", "alr-sw", "alr-sw-k", "alr-sw-t", "alr-watch", "alr-watch-st", "attention", "banner", "bar",
  "bar-bg", "bar-v", "bases", "blk", "body", "brand", "brow", "brow-m", "brow-main", "brow-nm", "brow-rs",
  "btn", "calm", "calm-ic", "card", "card-aside", "card-empty", "card-h", "cause", "cause-body", "cause-e",
  "cause-ic", "cause-q", "cause-t", "causes", "cfg", "cfg-err", "cfg-g", "cfg-r", "chain", "chain-ic",
  "chains", "chart", "chart-axis", "chart-card", "chart-empty", "chart-line", "chart-max", "charts", "chev",
  "chip", "clip", "cmd", "collapsed", "confirm", "copied", "cx-body", "cx-box", "cx-btnrow", "cx-card",
  "cx-cards", "cx-cmd", "cx-code", "cx-confirm", "cx-foot", "cx-gap", "cx-head", "cx-ic", "cx-kv", "cx-kv-cp",
  "cx-linkbtn", "cx-ln", "cx-note", "cx-num", "cx-radios", "cx-reveal", "cx-row2", "cx-sec", "cx-sel",
  "cx-sheet", "cx-soon", "cx-step", "cx-step-body", "cx-steps", "cx-tabs", "cx-tag", "cx-var", "cx-var-cp",
  "cx-var-head", "cx-var-val", "cx-veil", "cx-warn", "cx-who", "cx-x", "d", "danger", "danger-solid",
  "danger-zone", "del-ask", "del-badge", "del-body", "del-chip", "del-chip-l", "del-dialog", "del-foot",
  "del-head", "del-hint", "del-input", "del-keep", "del-lose", "del-titles", "del-x", "dialog", "dialog-title",
  "done", "dot", "empty", "erow", "erow-cnt", "erow-main", "erow-meta", "erow-msg", "erow-row", "err", "fi",
  "fi-ic", "flash", "full", "ghost", "hb", "hchart", "hchart-b", "hcharts", "head-actions", "health",
  "health-page", "help", "hmini", "hmini-k", "hmini-v", "hstack", "icon", "info", "inl", "input", "lab",
  "lab-gap", "lg", "list-count", "list-head", "list-note", "list-search", "list-sort", "list-tools", "live",
  "log-err", "log-note", "login-card", "login-error", "login-head", "login-note", "login-page", "login-submit",
  "menu", "menu-email", "menu-item", "menu-note", "mes", "mini", "mk", "mk-l", "mono", "mut", "mute", "n",
  "name", "name-in", "nb", "nb-card", "nb-choice", "nb-choices", "nb-done", "nb-error", "nb-foot", "nb-guide",
  "nb-h", "nb-input", "nb-label", "nb-remind", "nb-steps", "nb-sub", "nb-will", "nb-will-h", "now-fail",
  "now-sub", "num", "occ", "occ-none", "off", "ok", "on", "page-error", "page-head", "palette",
  "palette-backdrop", "palette-input", "palette-list", "palette-none", "palette-opt", "pct", "pill", "preview",
  "primary", "qrow", "qrow-main", "qrow-meta", "qrow-others", "qrow-sql", "quiet", "qx", "qx-acts", "r",
  "regen", "right", "row", "run", "run-dur", "run-what", "run-who", "runs", "s0", "s1", "sect", "sect-h",
  "sect-head", "seg", "sep", "sess", "sess-p", "sess-r", "settings-section", "sev-err", "sev-warn", "share",
  "shell", "side", "side-bases", "side-bottom", "side-group", "side-head", "side-label", "side-link",
  "side-list", "side-nav", "side-switch", "side-switcher", "side-toggle", "sm", "spark", "sql-block", "sr",
  "srv-fail-d", "srv-fails", "srv-go", "srv-head", "srv-line", "srv-lvl", "srv-m", "srv-mod", "srv-mod-h",
  "srv-mod-p", "srv-mod-s", "srv-mods", "srv-sub", "srv-tiles", "stale", "sub", "svc", "svc-id", "svc-item",
  "svc-lines", "svc-log", "svc-log-acts", "svc-log-note", "svc-main", "svc-nm", "svc-row", "svc-st", "svcs",
  "svcs-it", "switcher", "switcher-all", "switcher-label", "switcher-list", "switcher-menu", "tbl", "tbl-wrap",
  "tile", "tile-d", "tile-k", "tile-v", "tiles", "title-note", "title-row", "top", "top-btn", "top-title",
  "two", "upd-act", "upd-banner", "upd-banner-d", "upd-banner-main", "upd-banner-t", "upd-d", "upd-hd",
  "upd-hist", "upd-ic", "upd-main", "upd-none", "upd-res", "upd-row", "upd-rows", "upd-sect", "upd-st",
  "upd-sum", "upd-when", "val", "vd", "vd-act", "vd-ic", "vd-text", "w", "warn", "warn-text", "watch",
  "watch-name", "watch-row", "watch-why", "xbadge", "xbar", "xbar-gap", "xbody", "xcell", "xcheck", "xcopy",
  "xcopy-msg", "xdata", "xdef", "xdestroy", "xedit", "xediting", "xeditor", "xempty", "xemptyv", "xerr",
  "xerr-code", "xerr-msg", "xerr-note", "xfail", "xfilter", "xfilters", "xfilters-empty", "xfilters-foot",
  "xfilters-panel", "xfk", "xfkv", "xfkv-t", "xfoot", "xgo", "xgrid", "xhead", "xhist", "xhist-b", "xhist-ko",
  "xhist-meta", "xhist-ok", "xhist-sql", "xhist-stop", "xinner", "xitem", "xitem-ic", "xitem-meta",
  "xitem-name", "xkeys", "xlist", "xlist-head", "xlist-items", "xlist-msg", "xlist-search", "xmain", "xmenu",
  "xmenu-box", "xmode", "xmodes", "xmsg", "xnote", "xnull", "xnull-big", "xnullv", "xnum", "xnumv", "xopen",
  "xpane", "xpanel", "xpending", "xper", "xpk", "xplorer", "xreq", "xres", "xres-bar", "xres-scroll",
  "xres-tabs", "xres-time", "xresize", "xrestable", "xrole", "xrow", "xrtab", "xrtab-n", "xscroll", "xsel",
  "xside", "xside-body", "xside-error", "xside-foot", "xside-form", "xside-head", "xside-label", "xside-note",
  "xside-row", "xsort", "xsql", "xsql-main", "xsql-side", "xstruct", "xsubs", "xtab", "xtab-b", "xtab-ic",
  "xtab-x", "xtable", "xtabs", "xth", "xth-b", "xth-chev", "xth-menu", "xth-name", "xth-type", "xtitle",
  "xtype", "xval", "xwarn", "x-errline", "z",
];

const LEGACY = new Set(LEGACY_CLASSES);

/** Classes of `root` (and of its descendants, SVG included) that come from the old styles.css. */
export async function legacyClasses(root: Element): Promise<string[]> {
  const found = new Set<string>();
  for (const el of [root, ...root.querySelectorAll("[class]")]) {
    for (const c of (el.getAttribute("class") ?? "").split(/\s+/)) if (LEGACY.has(c)) found.add(c);
  }
  return [...found].sort();
}
