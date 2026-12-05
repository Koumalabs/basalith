import type { ReactNode } from "react";
import { Card, CardHeader, cn } from "../../ui";

// Card of a Health section (database and server): title (h2, name of the
// region), note on the right, then the content. Same header as "Right now".
export default function SectionCard({ id, titleId, title, aside, tools, headerClassName, className, cardClassName, children }: {
  id?: string;
  // Given: the section becomes a region named by its title.
  titleId?: string;
  title: string;
  aside?: ReactNode;
  // Tools placed right after the title (tabs), and classes of the header.
  tools?: ReactNode;
  headerClassName?: string;
  className?: string;
  // Classes of the card itself (for example h-full in a grid).
  cardClassName?: string;
  children: ReactNode;
}) {
  return (
    <section id={id} aria-labelledby={titleId} className={cn("min-w-0", className)}>
      <Card className={cardClassName}>
        <CardHeader titleAs="h2" id={titleId} title={title} actions={aside} className={headerClassName}>{tools}</CardHeader>
        {children}
      </Card>
    </section>
  );
}
