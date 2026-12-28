import { useEffect, useState } from "react";
import { useLocation, useNavigate } from "react-router";

/**
 * The step of a wizard, with an entry in the history for each, so that Back in the browser
 * goes one step back. What was filled in lives only as long as the page, so a reload starts over.
 */
export function useSteps() {
  const location = useLocation();
  const navigate = useNavigate();
  const [reached, setReached] = useState(0);
  const wanted = (location.state as { step?: number } | null)?.step ?? 0;
  const step = Math.min(wanted, reached);
  const go = (to: number, replace = false) => void navigate(location.pathname + location.search, { state: { step: to }, replace });
  useEffect(() => {
    if (wanted > reached) go(reached, true);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only an entry from before a reload is ahead
  }, [wanted]);
  return {
    step,
    next: () => { setReached(Math.max(reached, step + 1)); go(step + 1); },
    back: () => void navigate(-1),
  };
}
