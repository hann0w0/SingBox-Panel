import * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"
import { Loader2 } from "lucide-react"
import { cn } from "@/lib/util"
import { Slot } from "radix-ui"

const buttonVariants = cva(
  "inline-flex shrink-0 items-center justify-center gap-2 rounded-[var(--app-radius-control)] text-[13px] font-medium whitespace-nowrap transition-colors outline-none focus-visible:border-[var(--console-focus)] focus-visible:ring-2 focus-visible:ring-[var(--console-focus)]/20 disabled:pointer-events-none disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:aria-invalid:ring-destructive/40 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
  {
    variants: {
      variant: {
        default: "bg-primary text-primary-foreground hover:bg-primary/90",
        destructive:
          "bg-destructive text-white hover:bg-destructive/90 focus-visible:ring-destructive/20 dark:bg-destructive/60 dark:focus-visible:ring-destructive/40",
        outline:
          "border border-[var(--console-border-strong)] bg-[var(--console-container)] text-[var(--console-ink)] hover:border-[var(--console-border-hover)] hover:bg-[var(--console-hover)]",
        secondary:
          "bg-secondary text-secondary-foreground hover:bg-secondary/80",
        ghost:
          "hover:bg-[var(--console-hover)] hover:text-[var(--console-ink)]",
        link: "text-primary underline-offset-4 hover:underline",
      },
      size: {
        default: "h-[34px] px-3.5 py-1.5 has-[>svg]:px-3",
        xs: "h-6 gap-1 rounded-[var(--app-radius-control)] px-2 text-xs has-[>svg]:px-1.5 [&_svg:not([class*='size-'])]:size-3",
        sm: "h-7 gap-1.5 rounded-[var(--app-radius-control)] px-2.5 text-xs has-[>svg]:px-2",
        lg: "h-10 rounded-[var(--app-radius-control)] px-6 has-[>svg]:px-4",
        icon: "size-[34px]",
        "icon-xs": "size-6 rounded-[var(--app-radius-control)] [&_svg:not([class*='size-'])]:size-3",
        "icon-sm": "size-7",
        "icon-lg": "size-10",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  }
)

const Button = React.forwardRef<
  HTMLButtonElement,
  React.ComponentPropsWithoutRef<"button"> &
    VariantProps<typeof buttonVariants> & {
      asChild?: boolean
      loading?: boolean
    }
>(({ className, variant = "default", size = "default", asChild = false, loading = false, disabled, children, ...props }, ref) => {
  const Comp = asChild ? Slot.Root : "button"

  return (
    <Comp
      ref={ref}
      data-slot="button"
      data-variant={variant}
      data-size={size}
      disabled={disabled || loading}
      className={cn(buttonVariants({ variant, size, className }))}
      {...props}
    >
      {asChild ? (
        children
      ) : (
        <>
          {loading && <Loader2 className="size-3.5 animate-spin" />}
          {children}
        </>
      )}
    </Comp>
  )
})
Button.displayName = "Button"

export { Button, buttonVariants }
