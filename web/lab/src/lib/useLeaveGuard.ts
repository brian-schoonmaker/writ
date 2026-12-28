import { useEffect, useLayoutEffect, useRef } from "react";
import { useBlocker } from "react-router";

/**
 * Asks before unsaved work is lost: on links and Back within the console,
 * and on closing or reloading the tab. Returns a function that lets the next
 * navigation through (after saving, deleting, or running the draft).
 */
export function useLeaveGuard(dirty: boolean): () => void {
  const guarding = useRef(dirty);
  useLayoutEffect(() => {
    guarding.current = dirty;
  }, [dirty]);

  const blocker = useBlocker(({ currentLocation, nextLocation }) => guarding.current && currentLocation.pathname !== nextLocation.pathname);
  useEffect(() => {
    if (blocker.state !== "blocked") return;
    if (window.confirm("Leave without saving? Your changes will be lost.")) blocker.proceed();
    else blocker.reset();
  }, [blocker]);

  useEffect(() => {
    if (!dirty) return;
    const ask = (e: BeforeUnloadEvent) => {
      if (guarding.current) e.preventDefault();
    };
    window.addEventListener("beforeunload", ask);
    return () => window.removeEventListener("beforeunload", ask);
  }, [dirty]);

  return () => {
    guarding.current = false;
  };
}
