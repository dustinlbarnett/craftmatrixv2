import { useState } from "react";
import { Notice } from "@/components";

/** Lets a button stay on while something is missing, and says what once it is pressed. `where` is the step. */
export function useMissing(missing: string | null, where: string | number = 0) {
  const [asked, setAsked] = useState<string | number | null>(null);
  return {
    /** Goes on only if nothing is missing. */
    guard: (go: () => void) => () => {
      setAsked(missing ? where : null);
      if (!missing) go();
    },
    notice: missing && asked === where && <Notice tone="bad">{missing}</Notice>,
  };
}
