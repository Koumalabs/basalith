import { Check } from "lucide-react";
import { highlight } from "./highlight";
import type { Lang } from "./highlight";
import { useCopy } from "../useCopy";
import { Button, CodeBlock, type Size } from "../ui";

// Copy button: "Copied" (with a check icon) or "Copy failed" for a few seconds,
// announced by a neighboring status region. Successful copy: data-state="copied"
// (green outline and text, the only green state allowed).
export function CopyButton({ text, label = "Copy", size = "sm" }: {
  text: string;
  label?: string;
  size?: Size;
}) {
  const { state, copy } = useCopy();
  const shown = state === "ok"
    ? <><Check size={14} strokeWidth={1.7} aria-hidden="true" />Copied</>
    : state === "fail" ? "Copy failed" : label;
  return (
    <>
      <Button size={size} copied={state === "ok"} aria-label={label} onClick={() => void copy(text)}>
        {shown}
      </Button>
      <span className="sr-only" role="status">
        {state === "ok" ? "Copied" : state === "fail" ? "Copy failed here: select the text by hand." : ""}
      </span>
    </>
  );
}

// Numbered line: the number is CSS content (counter), neither copied nor read.
const LINE =
  "relative block pr-3.5 pl-9 whitespace-pre " +
  "before:absolute before:left-0 before:w-6 before:text-right before:text-t3 before:select-none " +
  "before:[counter-increment:ln] before:content-[counter(ln)]";

// Colored code block (CodeBlock of the board), one numbered line per line
// of `code`. `copyText`: what "Copy" writes, when the display is masked.
export function Code({ code, lang, copyText, label, className }: {
  code: string;
  lang: Lang;
  copyText?: string;
  label?: string;
  className?: string;
}) {
  return (
    <div role={label ? "region" : undefined} aria-label={label} className="min-w-0">
      <CodeBlock code={copyText ?? code} lang={lang} copy={<CopyButton text={copyText ?? code} />} className={className}>
        <span className="block [counter-reset:ln]">
          {highlight(code, lang).map((tokens, i) => (
            <span data-line="" className={LINE} key={i}>
              {tokens.length === 0
                ? " "
                : tokens.map((t, j) => (
                    <span key={j} className={t.kind === "plain" ? undefined : `syn-${t.kind}`}>{t.text}</span>
                  ))}
            </span>
          ))}
        </span>
      </CodeBlock>
    </div>
  );
}
