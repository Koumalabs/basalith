import {
  forwardRef,
  useState,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
} from "react";
import { ChevronDown, Eye, EyeOff } from "lucide-react";
import { Button, type Size } from "./Button";
import { cn } from "./cn";
import { useField } from "./Field";

// Values from the "Fields" section of systeme-design-v2.html (.input).
const FRAME_BASE =
  "flex min-w-0 items-center gap-2 rounded-sm border bg-bg-alt px-2.5 text-t1 transition-[border-color,box-shadow] duration-100 hover:border-line-3";
const FRAME = FRAME_BASE + " has-disabled:cursor-not-allowed has-disabled:opacity-50 [&_svg]:text-t3";
const FRAME_OK = "border-line-2 focus-within:border-brand-line focus-within:ring-3 focus-within:ring-brand-soft";
const FRAME_BAD = "border-err-line focus-within:border-err focus-within:ring-3 focus-within:ring-err-soft";
const NATIVE_OK = "border-line-2 focus:border-brand-line focus:ring-3 focus:ring-brand-soft";
const NATIVE_BAD = "border-err-line focus:border-err focus:ring-3 focus:ring-err-soft";
const HEIGHT: Record<Size, string> = { sm: "h-[26px] text-xs", md: "h-8 text-[13px]", lg: "h-9 text-[14px]" };

type ClassOptions = { size?: Size; invalid?: boolean; className?: string };

/**
 * Frame of a field that holds another editor (CodeMirror…): line-2 border, line-3 on
 * hover, green border and halo when the focus is inside. Same source as `Input`.
 */
export function fieldFrameClass(className?: string): string {
  return cn("border transition-[border-color,box-shadow] duration-100 hover:border-line-3", FRAME_OK, className);
}

/** Classes of a field frame, for the native `<input>` and `<select>` already in place. */
export function inputClass(o: ClassOptions = {}): string {
  const { size = "md", invalid, className } = o;
  return cn(
    FRAME_BASE,
    "disabled:cursor-not-allowed disabled:opacity-50",
    invalid ? NATIVE_BAD : NATIVE_OK,
    "outline-none placeholder:text-t3",
    HEIGHT[size],
    className,
  );
}

const INNER = "min-w-0 flex-1 border-0 bg-transparent p-0 text-inherit outline-0 placeholder:text-t3 disabled:cursor-not-allowed";

function joinIds(...ids: (string | undefined)[]) {
  return ids.filter(Boolean).join(" ") || undefined;
}

function frameClass(size: Size, invalid: boolean | undefined, className?: string) {
  return cn(FRAME, invalid ? FRAME_BAD : FRAME_OK, HEIGHT[size], className);
}

export type InputProps = Omit<InputHTMLAttributes<HTMLInputElement>, "size" | "prefix"> & {
  size?: Size;
  prefix?: ReactNode;
  suffix?: ReactNode;
  invalid?: boolean;
  /** Frame classes (the `className` attribute goes to the `<input>`). */
  frameClassName?: string;
};

export const Input = forwardRef<HTMLInputElement, InputProps>(function Input(
  { size = "md", prefix, suffix, invalid, frameClassName, className, id, ...rest },
  ref,
) {
  const f = useField();
  const bad = invalid ?? f.invalid;
  return (
    <div className={frameClass(size, bad, frameClassName)}>
      {prefix ? <span className="flex shrink-0 items-center text-t3">{prefix}</span> : null}
      <input
        {...rest}
        ref={ref}
        id={id ?? f.id}
        aria-invalid={bad ? true : rest["aria-invalid"]}
        aria-describedby={joinIds(rest["aria-describedby"], f.describedBy)}
        className={cn(INNER, className)}
      />
      {suffix ? <span className="ml-auto flex shrink-0 items-center gap-1">{suffix}</span> : null}
    </div>
  );
});

export type TextareaProps = TextareaHTMLAttributes<HTMLTextAreaElement> & { invalid?: boolean; frameClassName?: string };

export const Textarea = forwardRef<HTMLTextAreaElement, TextareaProps>(function Textarea(
  { invalid, frameClassName, className, id, ...rest },
  ref,
) {
  const f = useField();
  const bad = invalid ?? f.invalid;
  return (
    <div className={cn(FRAME, bad ? FRAME_BAD : FRAME_OK, "h-auto items-start py-2", frameClassName)}>
      <textarea
        {...rest}
        ref={ref}
        id={id ?? f.id}
        aria-invalid={bad ? true : rest["aria-invalid"]}
        aria-describedby={joinIds(rest["aria-describedby"], f.describedBy)}
        className={cn(INNER, "min-h-16 resize-y font-mono text-[12.5px]", className)}
      />
    </div>
  );
});

export type SelectProps = Omit<SelectHTMLAttributes<HTMLSelectElement>, "size" | "prefix"> & {
  size?: Size;
  prefix?: ReactNode;
  invalid?: boolean;
  frameClassName?: string;
};

/** Styled native `<select>`: the chevron is laid over it. */
export const Select = forwardRef<HTMLSelectElement, SelectProps>(function Select(
  { size = "md", prefix, invalid, frameClassName, className, id, children, ...rest },
  ref,
) {
  const f = useField();
  const bad = invalid ?? f.invalid;
  return (
    <div className={cn("relative", frameClass(size, bad, frameClassName), "cursor-pointer pr-0")}>
      {prefix ? <span className="shrink-0 text-t3">{prefix}</span> : null}
      <select
        {...rest}
        ref={ref}
        id={id ?? f.id}
        aria-invalid={bad ? true : rest["aria-invalid"]}
        aria-describedby={joinIds(rest["aria-describedby"], f.describedBy)}
        className={cn(INNER, "cursor-pointer appearance-none pr-7 text-t1", className)}
      >
        {children}
      </select>
      <ChevronDown aria-hidden="true" className="pointer-events-none absolute right-2.5 size-3.5" />
    </div>
  );
});

export type PasswordInputProps = Omit<InputProps, "type" | "suffix">;

export const PasswordInput = forwardRef<HTMLInputElement, PasswordInputProps>(function PasswordInput(props, ref) {
  const [shown, setShown] = useState(false);
  return (
    <Input
      {...props}
      ref={ref}
      type={shown ? "text" : "password"}
      suffix={
        <Button
          icon
          size="sm"
          variant="ghost"
          aria-label={shown ? "Hide" : "Show"}
          onClick={() => setShown((s) => !s)}
          className="-mr-1.5"
        >
          {shown ? <EyeOff aria-hidden="true" className="size-3.5" /> : <Eye aria-hidden="true" className="size-3.5" />}
        </Button>
      }
    />
  );
});
