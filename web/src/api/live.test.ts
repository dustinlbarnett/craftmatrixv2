import { QueryClient } from "@tanstack/react-query";
import { expect, test } from "vitest";
import { applyEvent } from "./live";

const instance = (id: string, state = "running") => ({ id, state });

test("live events change what is on screen", () => {
  const client = new QueryClient();
  client.setQueryData(["instances"], [instance("a"), instance("b")]);
  applyEvent(client, "instance", instance("a", "stopped"));
  expect(client.getQueryData(["instances"])).toEqual([instance("a", "stopped"), instance("b")]);
  expect(client.getQueryData(["instance", "a"])).toEqual(instance("a", "stopped"));
  applyEvent(client, "instance", instance("c"));
  expect(client.getQueryData(["instances"])).toHaveLength(3);
  applyEvent(client, "instance", instance("b", "removed"));
  expect(client.getQueryData<{ id: string }[]>(["instances"])!.map((i) => i.id)).toEqual(["a", "c"]);
});

test("does not invent a list that was never read", () => {
  const client = new QueryClient();
  applyEvent(client, "host", { id: "h" });
  expect(client.getQueryData(["hosts"])).toBeUndefined();
});

test("a job updates its batch, and its end refreshes the servers", () => {
  const client = new QueryClient();
  const job = { id: "j", batch_id: "b", state: "running", steps: [] };
  client.setQueryData(["batch", "b"], { id: "b", jobs: [job] });
  client.setQueryData(["instances"], []);
  applyEvent(client, "job", { ...job, progress: 50 });
  expect(client.getQueryData(["batch", "b"])).toEqual({ id: "b", jobs: [{ ...job, progress: 50 }] });
  expect(client.getQueryState(["instances"])!.isInvalidated).toBe(false);
  applyEvent(client, "job", { ...job, state: "succeeded" });
  expect(client.getQueryState(["instances"])!.isInvalidated).toBe(true);
});
