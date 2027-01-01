import { useEffect } from "react";
import { useLocation, useNavigate } from "react-router";

/**
 * The step of a wizard, with an entry in the history for each, so that Back in the browser
 * goes one step back. `reached` is the last step that the person has come to, and is kept with what was filled in.
 */
export function useSteps(reached: number, setReached: (step: number) => void) {
  const location = useLocation();
  const navigate = useNavigate();
  const wanted = (location.state as { step?: number } | null)?.step ?? 0;
  const step = Math.min(wanted, reached);
  const go = (to: number, replace = false) => void navigate(location.pathname + location.search, { state: { ...(location.state as object | null), step: to }, replace });
  useEffect(() => {
    if (wanted > reached) go(reached, true);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only an entry from before a reload or a new start is ahead
  }, [wanted, reached]);
  return {
    step,
    next: () => { setReached(Math.max(reached, step + 1)); go(step + 1); },
    back: () => void navigate(-1),
  };
}
