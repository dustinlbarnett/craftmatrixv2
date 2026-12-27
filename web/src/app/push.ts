import { api, call, type Schema } from "@/api";
import { deviceName } from "@/lib/device";
import { device, isApp, worker } from "./install";

/**
 * Whether this browser can show alerts. home-screen: an iPhone or iPad allows it only in the installed app.
 * untrusted: the browser does not trust the certificate. blocked: the person said no earlier.
 */
export type PushState = "on" | "off" | "blocked" | "home-screen" | "untrusted" | "unsupported";

const savedKey = "craftmatrix.push";

/** The endpoint that the control plane knows, to notice when the browser changed it. */
const saved = {
  get: () => { try { return localStorage.getItem(savedKey); } catch { return null; } },
  set: (endpoint: string | null) => {
    try {
      if (endpoint) localStorage.setItem(savedKey, endpoint);
      else localStorage.removeItem(savedKey);
    } catch {
      // Without storage, a changed address is only noticed on the alerts page.
    }
  },
};

export async function pushState(): Promise<{ state: PushState; endpoint?: string }> {
  if (device === "apple" && !isApp()) return { state: "home-screen" };
  if (!window.isSecureContext) return { state: "untrusted" };
  if (!("serviceWorker" in navigator) || !("PushManager" in window) || !("Notification" in window)) return { state: "unsupported" };
  const registration = await worker;
  if (!registration) return { state: "untrusted" };
  if (Notification.permission === "denied") return { state: "blocked" };
  const subscription = await registration.pushManager.getSubscription();
  return subscription ? { state: "on", endpoint: subscription.endpoint } : { state: "off" };
}

const bytesOf = (key: string) => Uint8Array.from(atob(key.replaceAll("-", "+").replaceAll("_", "/")), (c) => c.charCodeAt(0));
const same = (a: ArrayBuffer | null | undefined, b: Uint8Array) => !!a && a.byteLength === b.length && new Uint8Array(a).every((x, i) => x === b[i]);

/** Turns alerts on for this browser. Must start with a click, or browsers do not ask the person. */
export async function turnOn(pushKey: string): Promise<Schema["AlertChannel"]> {
  if ((await Notification.requestPermission()) !== "granted") throw new Error("The browser did not allow notifications.");
  return register(pushKey);
}

async function register(pushKey: string) {
  const registration = await worker;
  if (!registration) throw new Error("The browser does not trust this console's certificate.");
  await navigator.serviceWorker.ready;
  const key = bytesOf(pushKey);
  let subscription = await registration.pushManager.getSubscription();
  // It belongs to an earlier installation of the control plane at this address.
  if (subscription && !same(subscription.options.applicationServerKey, key)) {
    await subscription.unsubscribe();
    subscription = null;
  }
  subscription ??= await registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
  const { endpoint, keys } = subscription.toJSON();
  const channel = await call(api.PUT("/push-devices", { body: { name: deviceName(navigator.userAgent, navigator.maxTouchPoints), endpoint: endpoint!, p256dh: keys!.p256dh!, auth: keys!.auth! } }));
  saved.set(endpoint!);
  return channel;
}

/** Browsers change the address of a device from time to time. This tells the control plane, when the console opens. */
export async function renewDevice() {
  const known = saved.get();
  if (!known) return;
  const { state, endpoint } = await pushState();
  if (state === "on" && endpoint === known) return;
  if ((state === "on" || state === "off") && Notification.permission === "granted") await register((await call(api.GET("/alert-channels"))).push_key);
}

/** Ends alerts in this browser. The control plane notices with the next one, or was told already. */
export async function forgetDevice() {
  saved.set(null);
  try {
    await (await (await worker)?.pushManager?.getSubscription())?.unsubscribe();
  } catch {
    // Signing out must work anyway.
  }
}
