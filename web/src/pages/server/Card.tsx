import type { ReactNode } from "react";
import { CardHeader, Card as Surface } from "../../ui";

// Section of a Server page: h2 title (anchor `id`), note on the right, content.
export default function Card({ id, title, aside, children }: { id: string; title: string; aside?: string; children: ReactNode }) {
  return (
    <section aria-labelledby={id}>
      <Surface>
        <CardHeader titleAs="h2" id={id} title={title} actions={aside} />
        {children}
      </Surface>
    </section>
  );
}
