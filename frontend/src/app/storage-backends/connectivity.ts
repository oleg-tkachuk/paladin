import type { Notification } from "@/components/ui/Notification";
import type { TestBackendResponse } from "@/gen/paladin/admin/v1/backend_service_pb";

/** What a connectivity test found, as the toast that reports it. */
export function connectivityNotice(
  backendId: string,
  res: Pick<TestBackendResponse, "reachable" | "latencyMs" | "errorMessage">,
): Omit<Notification, "id"> {
  return res.reachable
    ? {
        type: "success",
        title: "Backend reachable",
        message: `${backendId} · ${res.latencyMs}ms`,
      }
    : {
        type: "error",
        title: "Backend unreachable",
        message: res.errorMessage
          ? `${backendId}: ${res.errorMessage}`
          : backendId,
      };
}
