"use client";

// The profile's switch for the sidebar's "Pinned & recent" section: the way
// back after "Hide this section", and the way to turn it off from here. The
// lists themselves are kept while it is off.
import { PreferenceSwitch } from "@/components/features/PreferenceSwitch";
import { useResourceLinks } from "@/hooks/useResourceLinks";

export function ResourceLinksField() {
  const { shown, setShown } = useResourceLinks();
  return (
    <PreferenceSwitch
      id="resource-links-shown"
      label="Pinned & recent"
      hint="List the resources you pinned and opened lately at the top of the sidebar. Off, the lists are kept and come back with it."
      checked={shown}
      onChange={async (on) => {
        await setShown(on);
        return "saved";
      }}
    />
  );
}
