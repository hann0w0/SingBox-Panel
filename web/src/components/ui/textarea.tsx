import * as React from "react"
import { cn } from "@/lib/util"

const Textarea = React.forwardRef<HTMLTextAreaElement, React.ComponentPropsWithoutRef<"textarea">>(function Textarea({ className, ...props }, ref) {
  return (
    <textarea
      ref={ref}
      data-slot="textarea"
      className={cn(
        "flex min-h-16 w-full rounded-[var(--app-radius-control)] border border-[var(--console-border-strong)] bg-[var(--console-container)] px-3 py-2 text-[13px] text-[var(--console-ink)] transition-colors outline-none placeholder:text-muted-foreground hover:border-[var(--console-border-hover)] focus-visible:border-[var(--console-focus)] focus-visible:ring-2 focus-visible:ring-[var(--console-focus)]/15 disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:aria-invalid:ring-destructive/40",
        className
      )}
      {...props}
    />
  )
})

export { Textarea }
