import { execFile } from "node:child_process";
import { createHmac } from "node:crypto";
import { connect } from "node:net";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../..", import.meta.url));

/** Runs a program in the repository and returns what it printed. */
export function run(program: string, args: string[], input = "", minutes = 6): Promise<string> {
  return new Promise((done, fail) => {
    const child = execFile(program, args, { cwd: root, timeout: minutes * 60_000, maxBuffer: 16 << 20 }, (error, out, err) => {
      if (error) fail(new Error(`${program} ${args.join(" ")}: ${error.message}\n${out}${err}`));
      else done(out + err);
    });
    // A program may end before it takes its input. Its exit code says if that is fine.
    child.stdin!.on("error", (e: NodeJS.ErrnoException) => { if (e.code !== "EPIPE") fail(e); });
    child.stdin!.end(input);
  });
}

/** Runs a shell command as root on one of the hosts of deploy/test/hosts.sh. */
export const onHost = (host: string, command: string, input = "") => run("docker", ["exec", "-i", `cm-e2e-${host}`, "sh", "-c", command], input);

export const addressOf = async (host: string) =>
  (await run("docker", ["inspect", "-f", "{{.NetworkSettings.Networks.bridge.IPAddress}}", `cm-e2e-${host}`])).trim();

/** The code an authenticator app shows for a key. */
export function codeFor(key: string, now = Date.now()): string {
  const bits = [...key.replace(/[\s=]/g, "").toUpperCase()].map((c) => "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567".indexOf(c).toString(2).padStart(5, "0")).join("");
  const secret = Buffer.from(bits.match(/.{8}/g)!.map((b) => parseInt(b, 2)));
  const step = Buffer.alloc(8);
  step.writeBigUInt64BE(BigInt(Math.floor(now / 30_000)));
  const sum = createHmac("sha1", secret).update(step).digest();
  return String((sum.readUInt32BE(sum[19]! & 15) & 0x7fffffff) % 1_000_000).padStart(6, "0");
}

function varint(n: number): Buffer {
  const out: number[] = [];
  for (; n > 127; n >>>= 7) out.push((n & 127) | 128);
  return Buffer.from([...out, n]);
}

/** Asks for the server list entry as a Minecraft client does. Rejects if nothing answers. */
export function ping(host: string, port: number): Promise<{ description: unknown; players: { max: number } }> {
  return new Promise((done, fail) => {
    const packet = (...parts: Buffer[]) => {
      const body = Buffer.concat(parts);
      return Buffer.concat([varint(body.length), body]);
    };
    const name = Buffer.from(host);
    const socket = connect({ host, port, timeout: 5_000 });
    let got = Buffer.alloc(0);
    socket.on("connect", () => {
      socket.write(packet(varint(0), varint(767), varint(name.length), name, Buffer.from([port >> 8, port & 255]), varint(1)));
      socket.write(packet(varint(0)));
    });
    socket.on("data", (data: Buffer) => {
      got = Buffer.concat([got, data]);
      const text = got.toString("utf8");
      try {
        done(JSON.parse(text.slice(text.indexOf("{"))));
        socket.destroy();
      } catch {
        // more is coming
      }
    });
    socket.on("timeout", () => socket.destroy(new Error(`${host}:${port} does not answer`)));
    socket.on("error", fail);
    socket.on("close", () => fail(new Error(`${host}:${port} closed the connection`)));
  });
}
