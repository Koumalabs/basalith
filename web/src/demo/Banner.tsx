// One line above the console: this is a demo, and where to get the real one.
// Its height is --demo-banner-h (demo.css), which the console's box subtracts.
export function Banner() {
  return (
    <div
      role="note"
      className="flex h-(--demo-banner-h) shrink-0 items-center justify-center gap-3 overflow-hidden border-b border-line bg-bg-alt px-4 text-[12px] text-t2"
    >
      <span className="min-w-0 truncate">Demo: fictional data, reset when you reload.</span>
      <a
        href="/docs/getting-started/quickstart/"
        className="shrink-0 rounded-xs font-medium text-brand underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand"
      >
        Install Basalith
      </a>
    </div>
  );
}
