import * as React from "react"
import { cn } from "@/lib/util"

const Input = React.forwardRef<HTMLInputElement, React.ComponentPropsWithoutRef<"input">>(function Input({ className, type, ...props }, ref) {
  return (
    <input
      type={type}
      ref={ref}
      data-slot="input"
      className={cn(
        "h-[34px] w-full min-w-0 rounded-[var(--app-radius-control)] border border-[var(--console-border-strong)] bg-[var(--console-container)] px-3 py-1 text-[13px] text-[var(--console-ink)] transition-colors outline-none selection:bg-primary selection:text-primary-foreground file:inline-flex file:h-7 file:border-0 file:bg-transparent file:text-sm file:font-medium file:text-foreground placeholder:text-muted-foreground hover:border-[var(--console-border-hover)] disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50",
        "focus-visible:border-[var(--console-focus)] focus-visible:ring-2 focus-visible:ring-[var(--console-focus)]/15",
        "aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:aria-invalid:ring-destructive/40",
        className
      )}
      {...props}
    />
  )
})

export { Input }
