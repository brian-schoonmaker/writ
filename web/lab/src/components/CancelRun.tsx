import { useMutation } from "@tanstack/react-query";
import { api } from "../api/client";
import { useMe } from "../me";

/** Stops a run in progress. */
export function CancelRun({ id }: { id: string }) {
  const me = useMe();
  const cancel = useMutation({ mutationFn: () => api.cancelRun(id) });
  return (
    <>
      {cancel.error && <span className="bad-hint" role="alert">{cancel.error.message}</span>}
      <button onClick={() => cancel.mutate()} disabled={!me.can.run || cancel.isPending || cancel.isSuccess}>
        {cancel.isPending || cancel.isSuccess ? "Canceling…" : "Cancel"}
      </button>
    </>
  );
}
