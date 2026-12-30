"use client";

// The profile's switch for the dashboard's getting-started list: the way
// back after Hide.
import { PreferenceSwitch } from "@/components/features/PreferenceSwitch";
import { useFirstRunShown } from "@/hooks/useFirstRunShown";

export function FirstRunField() {
  const { shown, setShown } = useFirstRunShown();
  return (
    <PreferenceSwitch
      id="first-run-shown"
      label="Getting started"
      hint="List the first steps of a new installation on the dashboard until each is done."
      checked={shown}
      onChange={async (on) => {
        await setShown(on);
        return "saved";
      }}
    />
  );
}
