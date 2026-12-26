import { useEffect } from "react";

/** "1 step", "3 steps". */
export const plural = (n: number, noun: string): string => `${n} ${noun}${n === 1 ? "" : "s"}`;

/** A name for a copy, within the length names may have. */
export const copyName = (name: string): string => `${name.slice(0, 59).replace(/-+$/, "")}-copy`;

/** Names the browser tab after the page. */
export function useTitle(title: string) {
  useEffect(() => {
    document.title = title ? `${title} · Writ lab` : "Writ lab";
  }, [title]);
}
