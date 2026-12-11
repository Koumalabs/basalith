import { CodeBlock } from "../../ui";

// A command you run yourself on the server, in monospace, with "Copy"
// (named "Copy <command>" for screen readers: a page often has several).
// The page never runs anything.
export default function CommandBlock({ cmd }: { cmd: string }) {
  return (
    <div data-cmd="" className="mt-2 min-w-0">
      <CodeBlock code={cmd} copyName={cmd} className="[&_pre]:whitespace-pre-wrap [&_pre]:[overflow-wrap:anywhere]" />
    </div>
  );
}
