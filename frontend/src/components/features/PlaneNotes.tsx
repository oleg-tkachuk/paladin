import { PLANE_REACH } from "@/lib/capability/planes";
import { T } from "@/lib/ui/typography";

/** One line per plane a form offers, saying what it reaches. */
export function PlaneNotes({ planes }: { planes: readonly string[] }) {
  return (
    <dl className={T.hint}>
      {planes.map((plane) => (
        <div key={plane} className="flex gap-1.5">
          <dt className="w-12 shrink-0 font-mono">{plane}</dt>
          <dd>{PLANE_REACH[plane]}</dd>
        </div>
      ))}
    </dl>
  );
}
