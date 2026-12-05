import { createContext, useContext, useId, type ReactNode } from "react";
import { TriangleAlert as AlertTriangle } from "lucide-react";
import { cn } from "./cn";

export type FieldContextValue = { id?: string; describedBy?: string; invalid?: boolean };

/** Link between a `Field` and the control it holds (id, description, error). */
export const FieldContext = createContext<FieldContextValue>({});
export const useField = () => useContext(FieldContext);

type FieldProps = {
  label: ReactNode;
  hint?: ReactNode;
  error?: ReactNode;
  htmlFor?: string;
  className?: string;
  children: ReactNode;
};

export function Field({ label, hint, error, htmlFor, className, children }: FieldProps) {
  const auto = useId();
  const id = htmlFor ?? auto;
  const hintId = `${id}-hint`;
  const errId = `${id}-err`;
  const describedBy = [hint ? hintId : null, error ? errId : null].filter(Boolean).join(" ") || undefined;
  return (
    <FieldContext.Provider value={{ id, describedBy, invalid: Boolean(error) }}>
      <div className={cn("flex min-w-0 flex-col gap-1.5", className)}>
        <label htmlFor={id} className="text-[13px] text-t2">
          {label}
        </label>
        {children}
        {hint ? (
          <p id={hintId} className="text-xs text-t3">
            {hint}
          </p>
        ) : null}
        {error ? (
          <p id={errId} role="alert" className="flex items-center gap-1.5 text-xs text-err-text">
            <AlertTriangle aria-hidden="true" className="size-3.5 shrink-0" />
            {error}
          </p>
        ) : null}
      </div>
    </FieldContext.Provider>
  );
}
