import { useCallback, useEffect, useRef, type InputHTMLAttributes, type ReactNode, type Ref } from "react";
import { Check, Minus } from "lucide-react";
import { cn } from "./cn";

// Values from the "Checkboxes, radios, switches" section of systeme-design-v2.html.
// Checked = white (t1), never green; active = tint, never a colored stroke.
const BOX_BASE =
  "peer size-4 shrink-0 cursor-pointer appearance-none border border-line-3 bg-bg-alt disabled:cursor-not-allowed disabled:opacity-50";
// Focus ring of the lone box; inside a ChoiceCard, the card carries it
// (and the global :focus-visible ring of index.css is turned off on the radio).
const RING = "focus-visible:outline-2 focus-visible:outline-brand focus-visible:outline-offset-2";
const BOX = `${BOX_BASE} ${RING}`;
const CHECKED = "checked:bg-t1 checked:border-t1";
const INDET = "indeterminate:bg-t1 indeterminate:border-t1";
const CHOICE_ON = "has-checked:bg-surface-3 has-checked:border-line-3";

/** Checked / active classes of Checkbox, Radio and ChoiceCard: no colored stroke. */
export const ACTIVE_CLASSES = `${CHECKED} ${INDET} ${CHOICE_ON}`;

/** Switch turned on: the only green exception (solid fill, border of the same family). */
export const SWITCH_ON_CLASSES = "aria-checked:bg-brand-solid aria-checked:border-brand-edge";

type NativeProps = Omit<InputHTMLAttributes<HTMLInputElement>, "type" | "size">;

const LABEL = "inline-flex cursor-pointer items-center gap-2 text-t1";

export type CheckboxProps = NativeProps & { indeterminate?: boolean; label?: ReactNode; ref?: Ref<HTMLInputElement> };

export function Checkbox({ indeterminate, label, className, ref: outer, ...rest }: CheckboxProps) {
  const ref = useRef<HTMLInputElement>(null);
  // React 19: `ref` is a prop. The component keeps its own (indeterminate state) and
  // passes the element to the caller (focus).
  const setRef = useCallback(
    (el: HTMLInputElement | null) => {
      ref.current = el;
      if (typeof outer === "function") outer(el);
      else if (outer) outer.current = el;
    },
    [outer],
  );
  useEffect(() => {
    if (ref.current) ref.current.indeterminate = Boolean(indeterminate);
  }, [indeterminate, rest.checked]);
  const box = (
    <span className="relative inline-grid shrink-0 place-items-center">
      <input {...rest} ref={setRef} type="checkbox" className={cn(BOX, "rounded-xs", CHECKED, INDET, className)} />
      <Check
        aria-hidden="true"
        strokeWidth={2.4}
        className="pointer-events-none absolute hidden size-3 text-black peer-checked:block peer-indeterminate:hidden"
      />
      <Minus aria-hidden="true" strokeWidth={2.4} className="pointer-events-none absolute hidden size-3 text-black peer-indeterminate:block" />
    </span>
  );
  return label ? (
    <label className={LABEL}>
      {box}
      {label}
    </label>
  ) : (
    box
  );
}

function RadioDot({ className, ring = true, ...rest }: NativeProps & { ring?: boolean }) {
  return (
    <span className="relative inline-grid shrink-0 place-items-center">
      <input {...rest} type="radio" className={cn(ring ? BOX : `${BOX_BASE} focus-visible:outline-none`, "rounded-full", CHECKED, className)} />
      <span aria-hidden="true" className="pointer-events-none absolute hidden size-2 rounded-full bg-black peer-checked:block" />
    </span>
  );
}

export type RadioProps = NativeProps & { label?: ReactNode };

export function Radio({ label, ...rest }: RadioProps) {
  return label ? (
    <label className={LABEL}>
      <RadioDot {...rest} />
      {label}
    </label>
  ) : (
    <RadioDot {...rest} />
  );
}

export type ChoiceCardProps = NativeProps & { title: ReactNode; description?: ReactNode };

export function ChoiceCard({ title, description, className, ...rest }: ChoiceCardProps) {
  return (
    <label
      className={cn(
        "flex cursor-pointer items-start gap-2.5 rounded-md border border-line-2 bg-surface p-3 not-has-checked:hover:bg-surface-2",
        CHOICE_ON,
        "has-focus-visible:outline-2 has-focus-visible:outline-brand has-focus-visible:outline-offset-2",
        className,
      )}
    >
      {/* No ring of its own: the card shows the focus (has-focus-visible). */}
      <RadioDot {...rest} ring={false} className="mt-0.5" />
      <span className="block">
        <b className="block font-medium text-t1">{title}</b>
        {description ? <small className="text-xs text-t2">{description}</small> : null}
      </span>
    </label>
  );
}

export type SwitchProps = {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label?: ReactNode;
  disabled?: boolean;
  className?: string;
  "aria-label"?: string;
};

export function Switch({ checked, onChange, label, disabled, className, "aria-label": ariaLabel }: SwitchProps) {
  const button = (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label ? undefined : ariaLabel}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={cn(
        "relative h-[18px] w-[30px] shrink-0 cursor-pointer rounded-full border border-line-3 bg-surface-3 p-0 transition-colors duration-150",
        "after:absolute after:top-0.5 after:left-0.5 after:size-3 after:rounded-full after:bg-t2 after:transition-transform after:duration-150 after:content-['']",
        "aria-checked:after:translate-x-3 aria-checked:after:bg-white",
        SWITCH_ON_CLASSES,
        "focus-visible:outline-2 focus-visible:outline-brand focus-visible:outline-offset-2 disabled:cursor-not-allowed disabled:opacity-50",
        className,
      )}
    />
  );
  return label ? (
    <label className={LABEL}>
      {button}
      {label}
    </label>
  ) : (
    button
  );
}
