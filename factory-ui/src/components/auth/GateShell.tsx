import type { ReactNode } from "react";

export function GateShell({
  header,
  error,
  children,
}: {
  header?: { title: string; description?: string };
  error: string;
  children: ReactNode;
}) {
  return (
    <main className="fixed inset-0 z-40 flex overflow-auto bg-background p-4 text-sm text-foreground">
      <div className="m-auto w-full max-w-[340px] space-y-5 text-center">
        {header && (
          <header className="space-y-2">
            <img
              src="/icons/factory.svg"
              alt=""
              width={104}
              height={104}
              className="mx-auto mb-5 size-[104px] drop-shadow-[0_0_48px_rgba(255,140,70,0.35)]"
            />
            <h1 className="text-3xl font-semibold tracking-tight">
              {header.title}
            </h1>
            {header.description && (
              <p className="break-words text-base text-muted-foreground">
                {header.description}
              </p>
            )}
          </header>
        )}
        {children}
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
      </div>
    </main>
  );
}
