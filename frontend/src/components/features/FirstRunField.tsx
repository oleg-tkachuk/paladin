"use client";

// The profile's switch for the dashboard's getting-started list: the way
// back after Hide.
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { useFirstRunShown } from "@/hooks/useFirstRunShown";
import { T } from "@/lib/ui/typography";

export function FirstRunField() {
  const { shown, setShown } = useFirstRunShown();
  return (
    <div className="flex items-start justify-between gap-4">
      <div className="space-y-1">
        <Label htmlFor="first-run-shown">Getting started</Label>
        <p className={T.hint}>
          List the first steps of a new installation on the dashboard until each
          is done.
        </p>
      </div>
      <Switch
        id="first-run-shown"
        checked={shown}
        onCheckedChange={(on) => void setShown(on).catch(() => undefined)}
      />
    </div>
  );
}
