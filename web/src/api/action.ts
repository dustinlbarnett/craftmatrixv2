import { useMutation, useQueryClient, type QueryKey } from "@tanstack/react-query";
import { useToast } from "@/components";
import { messageOf } from "./client";

type Options<Out, In> = {
  /** Said when it worked. */
  done?: string | ((out: Out, input: In) => string);
  /** Reads that this changes. */
  changes?: QueryKey[];
  onSuccess?: (out: Out, input: In) => void;
  /** The screen shows the error itself, so do not also show a message. */
  quiet?: boolean;
};

/** A change to the API. Refreshes what it affects, and always reports a failure. */
export function useAction<Out, In = void>(run: (input: In) => Promise<Out>, options: Options<Out, In> = {}) {
  const client = useQueryClient();
  const say = useToast();
  return useMutation({
    mutationFn: run,
    onSuccess: (out, input) => {
      for (const queryKey of options.changes ?? []) void client.invalidateQueries({ queryKey });
      if (options.done) say("good", typeof options.done === "function" ? options.done(out, input) : options.done);
      options.onSuccess?.(out, input);
    },
    onError: (error) => {
      if (!options.quiet) say("bad", messageOf(error) ?? "Something went wrong.");
    },
  });
}
