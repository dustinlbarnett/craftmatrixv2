import { Button, Notice, TextLink } from "@/components";
import { hideOffer, install, useInstallOffer } from "./install";

const steps = {
  button: "It then opens from your home screen, in its own window.",
  android: "Open the browser's menu and choose Add to Home screen or Install.",
  apple: "Choose Share, then Add to Home Screen. Share can be in the browser's menu.",
};

/** Tells people on a phone or tablet that the console can be an app, until they install it or say no. */
export function InstallNotice() {
  const offer = useInstallOffer();
  if (!offer) return null;
  return (
    <Notice
      title="Install CraftMatrix as an app"
      actions={
        <>
          {offer === "button" && <Button small kind="primary" onClick={() => void install()}>Install</Button>}
          <Button small onClick={hideOffer}>Not now</Button>
        </>
      }
    >
      {steps[offer]}
      {offer !== "button" && <> <TextLink to="/guide.html#install-the-console-as-an-app">Show me how</TextLink></>}
    </Notice>
  );
}
