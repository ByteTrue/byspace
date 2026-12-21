import type { ReactNode } from "react";
import { AppToaster, useToastHost } from "@/widgets/toast-host";
import { ToastApiProvider } from "./toast-api-context";

export { ToastApiProvider, useToast } from "./toast-api-context";

export function ToastProvider({ children }: { children: ReactNode }) {
  const host = useToastHost();
  return (
    <ToastApiProvider api={host.api}>
      {children}
      <AppToaster host={host} />
    </ToastApiProvider>
  );
}
