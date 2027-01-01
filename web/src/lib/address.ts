import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useLocation, useNavigate, useNavigationType } from "react-router";

/** Like useState, but also kept in the address, so that Back, a reload and a shared link show the same. What is as at the start is left out. */
export function useAddress<T extends Record<string, string>>(start: T): [T, (change: Partial<T>) => void] {
  const navigate = useNavigate();
  const { search, state } = useLocation();
  const [value, setValue] = useState<T>(() => {
    const now = new URLSearchParams(search);
    return Object.fromEntries(Object.entries(start).map(([k, v]) => [k, now.get(k) ?? v])) as T;
  });
  return [value, (change) => {
    setValue((now) => ({ ...now, ...change }));
    // From the browser, because two changes at once would not see each other here.
    const next = new URLSearchParams(window.location.search);
    for (const [k, v] of Object.entries(change) as [string, string][]) {
      if (v === start[k]) next.delete(k);
      else next.set(k, v);
    }
    void navigate({ search: next.toString() }, { replace: true, state: state as unknown });
  }];
}

const places = new Map<string, { pages: number; top: number }>();
type Results = { data?: { pages: unknown[] }; hasNextPage: boolean; isFetching: boolean; isError: boolean; fetchNextPage: () => unknown };

/** Brings the person back to the same place in a list of results. It is asked for again, because some sites do not allow keeping results. */
export function usePlace({ data, hasNextPage, isFetching, isError, fetchNextPage }: Results) {
  const { key } = useLocation();
  const back = useNavigationType() === "POP";
  const wanted = useRef(back ? places.get(key) : undefined);
  const pages = data?.pages.length ?? 0;
  useEffect(() => {
    const to = wanted.current;
    if (!to || pages === 0 || isFetching) return;
    if (pages < to.pages && hasNextPage && !isError) return void fetchNextPage();
    wanted.current = undefined;
    scrollTo(0, to.top);
  }, [pages, hasNextPage, isFetching, isError, fetchNextPage]);
  useLayoutEffect(() => {
    const keep = () => { if (!wanted.current && pages > 0) places.set(key, { pages, top: scrollY }); };
    keep();
    addEventListener("scroll", keep, { passive: true });
    return () => removeEventListener("scroll", keep);
  }, [key, pages]);
}
