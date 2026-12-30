// Next runs this file before the page hydrates, and so before its router
// starts listening to anything.
import { watchTraversals } from "@/lib/navigation/traversals";

watchTraversals();
