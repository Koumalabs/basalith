import type { HTMLAttributes, ReactNode } from "react";
import { cn } from "./cn";

type CardProps = HTMLAttributes<HTMLDivElement> & { interactive?: boolean; tone?: "default" | "danger" };

export function Card({ interactive, tone = "default", className, ...rest }: CardProps) {
  return (
    <div
      className={cn(
        "rounded-md border bg-surface",
        tone === "danger" ? "border-err-line" : "border-line-2",
        interactive && "cursor-pointer transition-colors duration-100 hover:border-line-3 hover:bg-surface-2",
        className,
      )}
      {...rest}
    />
  );
}

// Card header (board .card-h): title in weight 500, note on the right.
// `titleAs`: a real heading (h2, h3) when the card is a section; `id` names
// it for an aria-labelledby. `span` by default.
export function CardHeader({
  title,
  titleAs: Title = "span",
  id,
  actions,
  className,
  children,
}: {
  title: ReactNode;
  titleAs?: "span" | "h2" | "h3";
  id?: string;
  actions?: ReactNode;
  className?: string;
  // Content placed right after the title (tabs…), before the actions.
  children?: ReactNode;
}) {
  return (
    <div data-card-header="" className={cn("flex items-center gap-2.5 border-b border-line px-4 py-3", className)}>
      <Title id={id} className="m-0 text-[14px] font-medium">{title}</Title>
      {children}
      {actions && <span className="ml-auto inline-flex items-center gap-1.5 text-right text-[12px] text-t3">{actions}</span>}
    </div>
  );
}

export function CardBody({ className, ...rest }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn("px-4 py-3.5", className)} {...rest} />;
}

export function CardFooter({ className, ...rest }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      className={cn("flex justify-end gap-2 rounded-b-md border-t border-line bg-bg-alt px-4 py-2.5", className)}
      {...rest}
    />
  );
}

const TILE = {
  neutral: "border-line-2 bg-bg-alt text-t2",
  brand: "border-brand-line bg-brand-soft text-brand",
  warn: "border-warn-line bg-warn-soft text-warn",
  err: "border-err-line bg-err-soft text-err-text",
} as const;

export function IconTile({
  icon,
  tone = "neutral",
  size = "md",
  className,
}: {
  icon: ReactNode;
  tone?: keyof typeof TILE;
  size?: "sm" | "md";
  className?: string;
}) {
  return (
    <div
      aria-hidden="true"
      className={cn(
        "grid shrink-0 place-items-center border",
        size === "sm" ? "size-8 rounded-sm" : "size-11 rounded-md",
        TILE[tone],
        className,
      )}
    >
      {icon}
    </div>
  );
}

export function Fact({
  icon,
  label,
  value,
  tone,
  className,
  ...rest
}: Omit<HTMLAttributes<HTMLDivElement>, "children"> & {
  icon: ReactNode;
  label: ReactNode;
  value: ReactNode;
  tone?: keyof typeof TILE;
}) {
  return (
    <div className={cn("flex items-center gap-3.5", className)} {...rest}>
      <IconTile icon={icon} tone={tone} />
      <div className="min-w-0">
        <div className="text-[12px] text-t2">{label}</div>
        <div className="text-[15px]">{value}</div>
      </div>
    </div>
  );
}

// Dotted background: the radial gradient relies on a token only.
const DOTTED = "bg-[radial-gradient(var(--color-line-2)_1px,transparent_1px)] bg-[size:14px_14px]";

export function Empty({
  icon,
  title,
  description,
  actions,
  dotted,
  className,
}: {
  icon?: ReactNode;
  title?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  dotted?: boolean;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex flex-col items-center gap-1 rounded-md border border-dashed border-line-3 p-[26px] text-center text-t2",
        dotted && DOTTED,
        className,
      )}
    >
      {icon && <span className="mb-1.5 text-t3">{icon}</span>}
      {title && <b className="font-medium text-t1">{title}</b>}
      {description && <span>{description}</span>}
      {actions && <div className="mt-2.5 flex items-center gap-2">{actions}</div>}
    </div>
  );
}

export function DangerZone({
  title,
  titleAs: Title = "b",
  description,
  action,
  className,
}: {
  title: ReactNode;
  // Section heading (h2, h3) when the area is one; `b` by default.
  titleAs?: "b" | "h2" | "h3";
  description: ReactNode;
  action: ReactNode;
  className?: string;
}) {
  return (
    <Card tone="danger" className={className}>
      <CardBody className="flex items-center justify-between gap-4">
        <div>
          <Title className="m-0 block text-[13px] font-medium">{title}</Title>
          <div className="text-t2">{description}</div>
        </div>
        {action}
      </CardBody>
    </Card>
  );
}
