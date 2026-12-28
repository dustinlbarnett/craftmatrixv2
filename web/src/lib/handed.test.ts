import { expect, test } from "vitest";
import { hand, receive } from "./handed";

test("files wait for the page that uses them, and go there once", () => {
  const got: string[] = [];
  const use = (files: File[]) => void got.push(...files.map((f) => f.name));
  hand([new File([], "a.mcpack"), new File([], "world.zip")]);
  const end = receive(/\.mcpack$/, use);
  expect(got).toEqual(["a.mcpack"]);
  hand([new File([], "b.mcpack")]);
  expect(got).toEqual(["a.mcpack", "b.mcpack"]);
  end();
  hand([new File([], "c.mcpack")]);
  expect(got).toHaveLength(2);
  receive(/./, use)();
  expect(got).toEqual(["a.mcpack", "b.mcpack", "world.zip", "c.mcpack"]);
});
