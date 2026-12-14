import { Toggle, ToggleGroup } from "@ui-sdk/react/toggle";
import type { VariantProps } from "class-variance-authority";
import { type ComponentProps, createContext, useContext } from "react";
import { toggleVariants } from "@/components/ui/toggle";
import { cn } from "@/lib/utils";

type Look = VariantProps<typeof toggleVariants>;
type TabsProps = Omit<
  ComponentProps<typeof ToggleGroup<string>>,
  | "children"
  | "className"
  | "multiple"
  | "deselectable"
  | "value"
  | "defaultValue"
  | "onValueChange"
> &
  Look & {
    type: "single";
    spacing?: number;
    children?: React.ReactNode;
    className?: string;
    value?: string;
    defaultValue?: string;
    onValueChange?: (value: string) => void;
  };

const TabStyle = createContext<Look & { spacing: number }>({ spacing: 1 });

export function Tabs({
  type: _type,
  className,
  children,
  variant,
  size,
  spacing = 1,
  value,
  defaultValue,
  onValueChange,
  ...props
}: TabsProps) {
  return (
    <ToggleGroup
      data-variant={variant}
      data-size={size}
      data-spacing={spacing}
      style={{ "--gap": spacing } as React.CSSProperties}
      className={cn(
        "group/toggle-group flex w-fit items-center gap-[--spacing(var(--gap))] rounded-md data-[spacing=default]:data-[variant=outline]:shadow-xs",
        "tabs max-w-full overflow-x-auto overscroll-x-contain [scrollbar-width:none]",
        className,
      )}
      value={value === undefined ? undefined : value ? [value] : []}
      defaultValue={defaultValue ? [defaultValue] : undefined}
      onValueChange={([nextValue]) => onValueChange?.(nextValue ?? "")}
      {...props}
    >
      <TabStyle.Provider value={{ variant, size, spacing }}>
        {children}
      </TabStyle.Provider>
    </ToggleGroup>
  );
}

export function Tab({
  className,
  variant,
  size,
  ...props
}: Omit<ComponentProps<typeof Toggle>, "className" | "value"> &
  Look & { className?: string; value: string }) {
  const context = useContext(TabStyle);
  return (
    <Toggle
      data-variant={context.variant || variant}
      data-size={context.size || size}
      data-spacing={context.spacing}
      className={cn(
        toggleVariants({
          variant: context.variant || variant,
          size: context.size || size,
        }),
        "w-auto min-w-0 shrink-0 px-3 focus:z-10 focus-visible:z-10",
        "data-[spacing=0]:rounded-none data-[spacing=0]:shadow-none data-[spacing=0]:first:rounded-l-md data-[spacing=0]:last:rounded-r-md data-[spacing=0]:data-[variant=outline]:border-l-0 data-[spacing=0]:data-[variant=outline]:first:border-l",
        "tab data-disabled:pointer-events-none data-disabled:opacity-50",
        className,
      )}
      {...props}
    />
  );
}

/** A tab's count. While it is unknown (null) its place is kept, two digits wide, so the tabs don't move when it comes. */
export function TabCount({ n }: { n: React.ReactNode }) {
  if (n == null)
    return (
      <span aria-hidden="true" className="invisible tabular-nums">
        00
      </span>
    );
  return <span className="tabular-nums text-[var(--tab-ink3)]">{n}</span>;
}

export function TabBar<T extends string | number>({
  opts,
  cur,
  onPick,
  label,
  disabled,
  className,
}: {
  opts: readonly (readonly [T, React.ReactNode])[];
  cur: T;
  onPick: (value: T) => void;
  label?: string;
  disabled?: boolean;
  className?: string;
}) {
  return (
    <Tabs
      type="single"
      value={String(cur)}
      aria-label={label}
      title={label}
      disabled={disabled}
      onValueChange={(value) => {
        const option = opts.find(
          ([key]) => String(key) === (value || String(cur)),
        );
        if (option) onPick(option[0]);
      }}
      className={className}
    >
      {opts.map(([key, text]) => (
        <Tab key={String(key)} value={String(key)}>
          {text}
        </Tab>
      ))}
    </Tabs>
  );
}
