import { createContext, useContext, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, type Me } from "./api/client";

const local: Me = { mode: "local", can: { view: true, edit: true, run: true, decide: true } };

const MeContext = createContext<Me>(local);

/** Who's using the lab and what they may do, for every page. */
export function MeProvider({ children }: { children: ReactNode }) {
  const me = useQuery({ queryKey: ["me"], queryFn: api.me, staleTime: 60_000 });
  return <MeContext.Provider value={me.data ?? local}>{children}</MeContext.Provider>;
}

export function useMe(): Me {
  return useContext(MeContext);
}
