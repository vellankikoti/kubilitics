import * as React from "react";
import * as CheckboxPrimitive from "@radix-ui/react-checkbox";
import { Check, Minus } from "lucide-react";

import { cn } from "@/lib/utils";

/**
 * Standard rectangular checkbox.
 *
 * The corner radius is deliberately a FIXED 4px, not `rounded-sm`: the theme's
 * `--radius` is 1rem, which makes `rounded-sm` (`calc(var(--radius) - 4px)`)
 * 12px — on a 16px box that is a perfect circle, so every checkbox in every
 * table, filter and dialog read as a radio button ("can only pick one").
 * A checkbox is a square control; selection state must never look exclusive.
 *
 * Motion (Emil Kowalski design-engineering rules): transition only the
 * properties that change (never `all`), strong ease-out, <200ms, a small
 * press-scale for instant feedback, and none of it under reduced motion.
 * Supports `checked="indeterminate"` (select-all with a partial selection).
 */
const Checkbox = React.forwardRef<
  React.ElementRef<typeof CheckboxPrimitive.Root>,
  React.ComponentPropsWithoutRef<typeof CheckboxPrimitive.Root>
>(({ className, ...props }, ref) => (
  <CheckboxPrimitive.Root
    ref={ref}
    className={cn(
      "peer h-4 w-4 shrink-0 rounded-[4px] border border-muted-foreground/60 bg-background ring-offset-background",
      "transition-[background-color,border-color,transform] duration-150 ease-[cubic-bezier(0.23,1,0.32,1)]",
      "hover:border-primary active:scale-[0.92]",
      "data-[state=checked]:border-primary data-[state=checked]:bg-primary data-[state=checked]:text-primary-foreground",
      "data-[state=indeterminate]:border-primary data-[state=indeterminate]:bg-primary data-[state=indeterminate]:text-primary-foreground",
      "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2",
      "disabled:cursor-not-allowed disabled:opacity-50 disabled:active:scale-100",
      "motion-reduce:transition-none motion-reduce:active:scale-100",
      className,
    )}
    {...props}
  >
    <CheckboxPrimitive.Indicator
      className={cn(
        "flex items-center justify-center text-current",
        "data-[state=checked]:animate-in data-[state=checked]:zoom-in-50 data-[state=checked]:duration-150",
        "motion-reduce:animate-none",
      )}
    >
      {props.checked === "indeterminate" ? (
        <Minus className="h-3 w-3" strokeWidth={3} />
      ) : (
        <Check className="h-3 w-3" strokeWidth={3} />
      )}
    </CheckboxPrimitive.Indicator>
  </CheckboxPrimitive.Root>
));
Checkbox.displayName = CheckboxPrimitive.Root.displayName;

export { Checkbox };
