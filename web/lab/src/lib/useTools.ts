import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, type Setup, type Tool } from "../api/client";
import { useMe } from "../me";
import { asServerSays, isReal, withClasses } from "./scopes";

/** The tools a setup's agents can ask for, with the setup's word on what they do. */
export function useTools(setup: Setup | undefined): { tools: Tool[]; error: unknown; loading: boolean } {
  const me = useMe();
  const query = useQuery({
    queryKey: ["tools", setup && asServerSays(setup.upstream)],
    queryFn: () => (isReal(setup!.upstream) ? api.connect(asServerSays(setup!.upstream)) : api.tools(setup!.upstream.kind)),
    // Asking a real server connects to it, which only people who may run can.
    enabled: setup !== undefined && (!isReal(setup.upstream) || me.can.run === true),
    staleTime: Infinity,
    retry: false,
  });
  const tools = useMemo(() => (setup && query.data ? withClasses(query.data.tools, setup.upstream) : []), [setup, query.data]);
  return { tools, error: query.error, loading: query.isLoading };
}
