import type { ComponentProps } from "react";
import { factoryLinkedUrl } from "@/lib/factory-auth";

export function ChatImage({ alt = "", src, ...props }: ComponentProps<"img">) {
  return <img {...props} alt={alt} src={src && factoryLinkedUrl(src)} />;
}
