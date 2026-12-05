import type { ButtonHTMLAttributes, MouseEvent, ReactNode, Ref } from "react";
import { cn } from "./cn";

export type ButtonVariant = "primary" | "secondary" | "ghost" | "danger" | "danger-solid" | "link";
export type Size = "sm" | "md" | "lg";

// Values taken from the "Buttons" section of systeme-design-v2.html.
const BASE =
  "inline-flex items-center justify-center gap-1.5 rounded-sm border font-medium whitespace-nowrap cursor-pointer " +
  "transition-colors duration-100 " +
  "focus-visible:outline-2 focus-visible:outline-brand focus-visible:outline-offset-2 " +
  "disabled:opacity-45 disabled:cursor-not-allowed disabled:pointer-events-none " +
  "aria-disabled:pointer-events-none aria-disabled:opacity-45 aria-disabled:cursor-not-allowed " +
  "[&_kbd]:ml-0.5 [&_kbd]:font-mono [&_kbd]:text-[11px] [&_kbd]:text-t3";

const SIZE: Record<Size, string> = {
  sm: "h-[26px] px-[9px] text-[12px]",
  md: "h-[30px] px-[11px] text-[13px]",
  lg: "h-9 px-3.5 text-[14px]",
};
const ICON: Record<Size, string> = { sm: "w-[26px] px-0", md: "w-[30px] px-0", lg: "w-9 px-0" };

const VARIANT: Record<ButtonVariant, string> = {
  primary:
    "bg-brand-solid border-brand-edge text-white enabled:hover:bg-brand-solid-h enabled:hover:border-brand enabled:active:bg-brand-solid-press [&_kbd]:text-white/70",
  secondary:
    "bg-surface border-line-2 text-t1 enabled:hover:bg-surface-2 enabled:hover:border-line-3 enabled:active:bg-surface-3",
  ghost:
    "bg-transparent border-transparent text-t2 enabled:hover:bg-surface-2 enabled:hover:text-t1 enabled:active:bg-surface-3",
  danger:
    "bg-transparent border-err-line text-err-text enabled:hover:bg-err-soft enabled:hover:border-err enabled:active:bg-err-soft",
  "danger-solid":
    "bg-err-solid border-err text-white enabled:hover:bg-err-solid-h enabled:active:brightness-90 " +
    "disabled:opacity-100 disabled:bg-err-soft disabled:border-err-line disabled:text-err-text",
  link:
    "h-auto px-0 bg-transparent border-transparent text-t2 underline decoration-line-3 underline-offset-[3px] " +
    "enabled:hover:text-t1 enabled:hover:decoration-t3 enabled:active:text-t1",
};

/** Classes of the active state (aria-pressed): read from the tint and the text, no colored stroke. */
export const ACTIVE_CLASSES =
  "bg-surface-3 border-line-3 text-t1 enabled:hover:bg-surface-3 enabled:hover:border-line-3 enabled:hover:text-t1";

// "Copied" is a confirmation: the only state allowed to carry green.
const COPIED_CLASSES = "border-brand-line text-brand enabled:hover:border-brand-line enabled:hover:text-brand";

export type ButtonClassOptions = {
  variant?: ButtonVariant;
  size?: Size;
  icon?: boolean;
  pressed?: boolean;
  copied?: boolean;
  full?: boolean;
  className?: string;
};

/** Classes of a button, also for a `<Link>` or an `<a>` that looks like one. */
export function buttonClass(o: ButtonClassOptions = {}): string {
  const { variant = "secondary", size = "md", icon, pressed, copied, full, className } = o;
  return cn(
    BASE,
    SIZE[size],
    icon && ICON[size],
    VARIANT[variant],
    "leading-none",
    pressed && ACTIVE_CLASSES,
    copied && COPIED_CLASSES,
    full && "w-full",
    className,
  );
}

export function Spinner({ size = 14 }: { size?: 14 | 16 }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "inline-block shrink-0 animate-spin [animation-duration:.7s] rounded-full border-[1.5px] border-current border-r-transparent",
        size === 14 ? "size-3.5" : "size-4",
      )}
    />
  );
}

export type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & {
  // React 19: `ref` is a regular prop, passed to the <button> through `rest`.
  ref?: Ref<HTMLButtonElement>;
  variant?: ButtonVariant;
  size?: Size;
  icon?: boolean;
  loading?: boolean;
  pressed?: boolean;
  copied?: boolean;
  full?: boolean;
};

export function Button({
  variant,
  size,
  icon,
  loading,
  pressed,
  copied,
  full,
  className,
  type = "button",
  disabled,
  onClick,
  children,
  ...rest
}: ButtonProps) {
  const handleClick = (e: MouseEvent<HTMLButtonElement>) => {
    if (rest["aria-disabled"] === true || rest["aria-disabled"] === "true") {
      e.preventDefault();
      return;
    }
    onClick?.(e);
  };
  return (
    <button
      {...rest}
      type={type}
      disabled={disabled || loading}
      aria-busy={loading ? true : undefined}
      aria-pressed={pressed === undefined ? rest["aria-pressed"] : pressed}
      data-state={copied ? "copied" : undefined}
      className={buttonClass({ variant, size, icon, pressed, copied, full, className })}
      onClick={handleClick}
    >
      {loading ? <Spinner size={size === "lg" ? 16 : 14} /> : null}
      {children}
    </button>
  );
}

/** Split button: inner corners at 0, overlapping borders. */
export function ButtonGroup({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div
      role="group"
      className={cn(
        "inline-flex [&>*:not(:first-child)]:-ml-px [&>*:not(:first-child)]:rounded-l-none [&>*:not(:last-child)]:rounded-r-none",
        className,
      )}
    >
      {children}
    </div>
  );
}

/** Classes of the active option of the segmented control, no colored stroke. */
export const SEGMENTED_ACTIVE_CLASSES = "aria-pressed:bg-surface-3 aria-pressed:text-t1";

export function Segmented<V extends string>({
  options,
  value,
  onChange,
  "aria-label": ariaLabel,
}: {
  options: { value: V; label: ReactNode }[];
  value: V;
  onChange: (v: V) => void;
  "aria-label": string;
}) {
  return (
    <div
      role="group"
      aria-label={ariaLabel}
      className="inline-flex gap-0.5 rounded-sm border border-line-2 bg-bg-alt p-0.5"
    >
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={o.value === value}
          onClick={() => onChange(o.value)}
          className={cn(
            "h-6 cursor-pointer rounded-xs border-0 bg-transparent px-2.5 text-[12px] text-t2 hover:text-t1",
            "focus-visible:outline-2 focus-visible:outline-brand focus-visible:outline-offset-2",
            SEGMENTED_ACTIVE_CLASSES,
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}
